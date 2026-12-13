package updater

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"
)

const healthFlag = "--dr-update-health-v2"

type launchProof struct {
	Product   string
	Version   string
	Challenge string
}

func (p launchProof) response() string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte("data-recovery/health/v2\x00"+p.Product+"\x00"+p.Version+"\x00"+p.Challenge)))
}

var probe struct {
	acknowledged atomic.Bool
	product      string
	response     string
	out          *os.File
	once         sync.Once
	err          error
}

// InHealthCheck is initialized only by RunHelper at the entry point. A normal
// invocation has no channel through which it could confirm a pending install.
func InHealthCheck() bool { return probe.product != "" && !probe.acknowledged.Load() }

func prepareHealth(product string) error {
	var p launchProof
	if !validProduct(product) || json.NewDecoder(io.LimitReader(os.Stdin, 1024)).Decode(&p) != nil ||
		p.Product != product || p.Version != Version || len(p.Challenge) != 26 {
		return errInvalidUpdate
	}
	// Reserve the inherited private pipe for exactly one response. Desktop
	// diagnostics must not fill it, or hit SIGPIPE after the helper exits.
	devnull, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	probe.product, probe.response, probe.out = product, p.response(), os.Stdout
	os.Stdout = devnull
	os.Args = os.Args[:1]
	return nil
}

// ReportHealthy should be called after the desktop DOM is ready or the CLI
// initialization checks have succeeded. It is inert for ordinary invocations.
func ReportHealthy(product string) error {
	if !InHealthCheck() {
		return nil
	}
	if product != probe.product {
		return errInvalidUpdate
	}
	probe.once.Do(func() {
		_, err := io.WriteString(probe.out, probe.response)
		probe.err = errors.Join(err, probe.out.Close())
		if probe.err == nil {
			probe.acknowledged.Store(true)
		}
	})
	return probe.err
}

var errUnhealthy = errors.New("新版未在时限内通过启动确认，或启动后异常退出")

func checkLaunch(exe, product, version string, timeout, grace time.Duration) error {
	proof := launchProof{product, version, rand.Text()}
	r, w, err := os.Pipe()
	if err != nil {
		return err
	}
	defer r.Close()
	defer w.Close()
	cmd := exec.Command(exe, healthFlag) // #nosec G204 -- the verified installation, no user arguments
	cmd.Dir = filepath.Dir(exe)
	input, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	defer input.Close()
	cmd.Stdout = w
	if err = cmd.Start(); err != nil {
		return err
	}
	_ = w.Close()
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	stop := func() error {
		_ = cmd.Process.Kill()
		<-done
		return errUnhealthy
	}
	if json.NewEncoder(input).Encode(proof) != nil {
		return stop()
	}
	_ = input.Close()
	ack := make(chan bool, 1)
	go func() {
		var b [64]byte
		_, e := io.ReadFull(r, b[:])
		ack <- e == nil && string(b[:]) == proof.response()
	}()
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	select {
	case accepted := <-ack:
		if !accepted {
			return stop()
		}
	case <-deadline.C:
		return stop()
	}
	if product == "cli" {
		select {
		case err = <-done:
			if err != nil {
				return errUnhealthy
			}
			return nil
		case <-deadline.C:
			return stop()
		}
	}
	// A desktop that merely reached DOM-ready and then crashed must not
	// displace the working installation. Leave a healthy desktop running.
	select {
	case <-done:
		return errUnhealthy
	case <-time.After(grace):
		return nil
	case <-deadline.C:
		return stop()
	}
}
