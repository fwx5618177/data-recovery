// Command update-control manages signed rollouts. Mutations are local
// operations on a private SQLite database. No remote admin API is exposed.
package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"data-recovery/internal/safefile"
	"data-recovery/internal/updatecontrol"
)

const usage = `update-control <command> [flags]
  keygen --out KEY --pub PUBLIC
  init --state NEW_DIR --release-pub RELEASE_PUBLIC --control-pub PUBLIC
  publish --state DIR --channel stable|beta|canary --release JSON --signature SIG [--rollout 1 --step 0 --auto-rollback]
  status --state DIR --channel CHANNEL
  pause|resume|withdraw|rollback|mark-good --state DIR --channel CHANNEL --expect SEQUENCE
  target --state DIR --channel CHANNEL --expect SEQUENCE --rules JSON
  rollout --state DIR --channel CHANNEL --expect SEQUENCE --rollout PERCENT
  serve --state DIR [--key FILE] [--listen 127.0.0.1:8787]
Use <command> -h for flags. See docs/updates/UPDATER-CONTROL.md for signing and recovery`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdout); err != nil && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func readPublic(path string) (ed25519.PublicKey, error) {
	b, err := safefile.Read(path, 4096)
	if err != nil {
		return nil, err
	}
	return updatecontrol.ParsePublic(b)
}

func generate(path, pub string, out io.Writer) error {
	if path == "" || pub == "" || path == pub {
		return errors.New("provide distinct new --out and --pub paths")
	}
	key, err := updatecontrol.GenerateKey(path)
	if err != nil {
		return err
	}
	encoded := base64.StdEncoding.EncodeToString(key)
	f, err := os.OpenFile(pub, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return fmt.Errorf("private key created, unable to write public file: %w", err)
	}
	_, err = fmt.Fprintln(f, encoded)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(map[string]string{"publicKey": encoded})
}

func run(ctx context.Context, args []string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	cmd := args[0]
	if cmd == "help" || cmd == "--help" || cmd == "-h" {
		_, err := fmt.Fprintln(out, usage)
		return err
	}
	f := flag.NewFlagSet(cmd, flag.ContinueOnError)
	f.SetOutput(out)
	var dir, channel, release, sig, key, pub, listen, rules string
	var expect int64
	rollout := -1
	p := updatecontrol.DefaultPolicy()
	if cmd != "keygen" {
		f.StringVar(&dir, "state", "", "private control directory")
	}
	if cmd != "keygen" && cmd != "init" && cmd != "serve" {
		f.StringVar(&channel, "channel", "", "stable, beta or canary")
	}
	switch cmd {
	case "keygen":
		f.StringVar(&key, "out", "", "new private key file (owner-only directory)")
		f.StringVar(&pub, "pub", "", "new base64 public key file")
	case "init":
		f.StringVar(&release, "release-pub", "", "offline release public key")
		f.StringVar(&pub, "control-pub", "", "online control public key")
	case "serve":
		f.StringVar(&key, "key", "", "online private key file or set DR_CONTROL_KEY")
		f.StringVar(&listen, "listen", "127.0.0.1:8787", "numeric loopback address and port")
	case "publish":
		f.StringVar(&release, "release", "", "raw offline-signed JSON")
		f.StringVar(&sig, "signature", "", "raw or base64 Ed25519 signature")
		f.IntVar(&rollout, "rollout", 1, "initial whole percentage")
		f.IntVar(&p.Step, "step", p.Step, "auto-increment percentage points, 0 for manual")
		f.IntVar(&p.ObserveMinutes, "minutes", p.ObserveMinutes, "minimum minutes per stage")
		f.IntVar(&p.MinReports, "samples", p.MinReports, "minimum reports per product and stage (at least 20)")
		f.IntVar(&p.PromoteBelow, "promote-below", p.PromoteBelow, "advance when failure percentage is strictly below this")
		f.IntVar(&p.StopAt, "stop-at", p.StopAt, "withdraw at or above this failure percentage")
		f.IntVar(&p.Critical, "critical", p.Critical, "stop after this many crashes and rollbacks even before sampling")
		f.BoolVar(&p.AutoRollback, "auto-rollback", false, "restore a valid mark-good target on withdrawal")
	case "target", "rollout", "mark-good", "pause", "resume", "withdraw", "rollback":
		f.Int64Var(&expect, "expect", 0, "reviewed sequence from status")
		if cmd == "target" {
			f.StringVar(&rules, "rules", "", "JSON replacement for minimumVersion, allow and deny")
		}
		if cmd == "rollout" {
			f.IntVar(&rollout, "rollout", -1, "target percentage (0..100)")
		}
	case "status":
	default:
		return errors.New(usage)
	}
	if err := f.Parse(args[1:]); err != nil {
		return err
	}
	if f.NArg() != 0 {
		return errors.New("unexpected positional arguments")
	}
	if cmd == "keygen" {
		return generate(key, pub, out)
	}
	if dir == "" {
		return errors.New("--state required")
	}
	if cmd == "init" {
		releaseKey, err := readPublic(release)
		if err != nil {
			return err
		}
		onlineKey, err := readPublic(pub)
		if err != nil {
			return err
		}
		if err := updatecontrol.Init(ctx, dir, releaseKey, onlineKey); err != nil {
			return err
		}
		return json.NewEncoder(out).Encode(map[string]string{"status": "initialized"})
	}
	s, err := updatecontrol.Open(ctx, dir)
	if err != nil {
		return err
	}
	defer s.Close()
	switch cmd {
	case "serve":
		return serve(ctx, s, listen, key)
	case "target":
		raw, err := safefile.Read(rules, 256<<10)
		if err != nil {
			return err
		}
		if err = s.Target(ctx, channel, expect, raw); err != nil {
			return err
		}
	case "publish":
		raw, err := safefile.Read(release, 1<<20)
		if err != nil {
			return err
		}
		signature, err := safefile.Read(sig, 256)
		if err != nil {
			return err
		}
		if len(signature) != ed25519.SignatureSize {
			signature, err = base64.StdEncoding.DecodeString(string(bytes.TrimSpace(signature)))
			if err != nil {
				return errors.New("invalid release signature encoding")
			}
		}
		if err = s.Publish(ctx, channel, raw, signature, rollout, p); err != nil {
			return err
		}
	case "status":
	default:
		if expect < 1 {
			return errors.New("--expect must name a reviewed positive sequence")
		}
		if err = s.Change(ctx, channel, cmd, expect, rollout); err != nil {
			return err
		}
	}
	status, err := s.Status(ctx, channel)
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(status)
}

func serve(ctx context.Context, store *updatecontrol.Store, listen, path string) error {
	host, _, err := net.SplitHostPort(listen)
	if err != nil || !net.ParseIP(host).IsLoopback() {
		return errors.New("listener must be a numeric loopback address")
	}
	key, err := updatecontrol.LoadKey(path)
	if err != nil {
		return err
	}
	defer clear(key)
	handler, err := store.Handler(key)
	if err != nil {
		return err
	}
	listener, err := net.Listen("tcp", listen)
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second,
		WriteTimeout: 15 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 8192,
		ErrorLog: log.New(io.Discard, "", 0)}
	done := make(chan error, 1)
	go func() { done <- srv.Serve(listener) }()
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	fmt.Fprintln(os.Stderr, "update-control listening on", listener.Addr())
	for {
		select {
		case <-ctx.Done():
			shutdown, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			return srv.Shutdown(shutdown)
		case err := <-done:
			return err
		case <-tick.C:
			if err := store.Tick(ctx); err != nil {
				fmt.Fprintln(os.Stderr, "rollout evaluation failed, check local status and signed release validity")
			}
		}
	}
}
