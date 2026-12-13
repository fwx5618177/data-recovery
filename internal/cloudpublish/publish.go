// Package cloudpublish conditionally creates and verifies three encrypted
// WebDAV or regional S3 objects. No network or credential lookup occurs during review.
package cloudpublish

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"slices"
	"time"

	"data-recovery/internal/storageplan"
)

type Report struct {
	ArchiveID     string   `json:"archiveId"`
	ArchiveSHA256 string   `json:"archiveSha256"`
	RequiredParts int      `json:"requiredParts"`
	Approval      string   `json:"approval"`
	Status        string   `json:"status"`
	Parts         []Object `json:"parts"`
	StateBinding  string   `json:"stateBinding,omitempty"`
	AbortPart     int      `json:"abortPart,omitempty"`
	UploadSHA256  string   `json:"uploadSha256,omitempty"`
}

type Object struct {
	Number       int    `json:"number"`
	Host         string `json:"host"`
	Name         string `json:"object"`
	TargetSHA256 string `json:"targetSha256"`
	Bytes        int64  `json:"bytes"`
	SHA256       string `json:"sha256"`
	Status       string `json:"status"`
	Protocol     string `json:"protocol,omitempty"`
	SegmentBytes int64  `json:"segmentBytes,omitempty"`
}

var errArchive = errors.New("三片本地归档认证失败，请检查目录、密码和文件完整性")

// Run verifies the complete local archive before either preview or publish.
// On a remote error a non-nil incomplete report identifies all confirmed parts.
func Run(ctx context.Context, parts []string, config string, password []byte, approval string) (*Report, error) {
	return run(ctx, parts, config, password, approval, transport(), os.Getenv)
}

func run(ctx context.Context, parts []string, config string, password []byte, approval string, rt http.RoundTripper, env func(string) string) (*Report, error) {
	return publish(ctx, parts, config, password, approval, "", 0, rt, env)
}

// RunWithState enables resumable S3 uploads. An explicit abortPart (1..3)
// selects a distinct operation with its own preview and approval.
func RunWithState(ctx context.Context, parts []string, config string, password []byte, approval, state string, abortPart int) (*Report, error) {
	return publish(ctx, parts, config, password, approval, state, abortPart, transport(), os.Getenv)
}

func publish(ctx context.Context, parts []string, config string, password []byte, approval, state string, abortPart int, rt http.RoundTripper, env func(string) string) (*Report, error) {
	if abortPart < 0 || abortPart > 3 || abortPart > 0 && state == "" {
		return nil, errState
	}
	for _, part := range parts {
		if !localPath(part) {
			return nil, errArchive
		}
	}
	receipt, err := storageplan.Verify(ctx, parts, password)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil || len(receipt.Parts) != 3 {
		return nil, errArchive
	}
	targets, err := loadTargets(config)
	if err != nil {
		return nil, err
	}
	local, err := json.Marshal(receipt)
	if err != nil {
		return nil, errArchive
	}
	report := &Report{ArchiveID: receipt.ID, ArchiveSHA256: fmt.Sprintf("%x", sha256.Sum256(local)), RequiredParts: receipt.RequiredParts, Status: "preview"}
	hasS3 := false
	for i, p := range receipt.Parts {
		if p.Number != i+1 || p.Bytes <= 0 || len(p.SHA256) != 64 {
			return nil, errArchive
		}
		protocol := ""
		var segment int64
		if targets[i].S3 != nil {
			hasS3 = true
			if p.Bytes > s3MaxObject || state == "" && p.Bytes > s3Limit {
				return nil, errS3Size
			}
			protocol = "s3"
			if state != "" {
				segment = segmentSize(p.Bytes)
			}
		}
		name := fmt.Sprintf("%s-part-%d.dr3", receipt.ID, p.Number)
		report.Parts = append(report.Parts, Object{
			Number: p.Number, Protocol: protocol, SegmentBytes: segment, Host: targets[i].Host, Name: name, Bytes: p.Bytes, SHA256: p.SHA256,
			TargetSHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(targets[i].URL+name))), Status: "planned",
		})
	}
	if state != "" {
		if !hasS3 || abortPart > 0 && targets[abortPart-1].S3 == nil {
			return nil, errState
		}
		report.StateBinding, err = stateBinding(state)
		if err != nil {
			return nil, err
		}
	}
	report.Approval, err = publishApproval(*report, targets)
	if err != nil {
		return nil, errArchive
	}
	if abortPart != 0 {
		return abortOne(ctx, report, targets, state, password, abortPart, approval, rt, env)
	}
	if approval == "" {
		return report, nil
	}
	if approval != report.Approval {
		return nil, errors.New("审批摘要与当前归档或云端目标不一致，请重新预览")
	}
	var journal *uploadJournal
	if state != "" {
		journal, err = openJournal(state, report, password, true)
		if err != nil {
			return nil, err
		}
		defer journal.close()
		for _, item := range report.Parts {
			if item.SegmentBytes != 0 {
				if _, err = journal.load(item.Number); err != nil {
					return nil, err
				}
			}
		}
	}
	auth, err := credentials(report.Parts, targets, env)
	if err != nil {
		return nil, err
	}
	client := webdavClient(rt)
	defer client.CloseIdleConnections()
	report.Status = "incomplete"
	for i, p := range receipt.Parts {
		if err = ctx.Err(); err != nil {
			return report, err
		}
		item := &report.Parts[i]
		if item.SegmentBytes != 0 {
			item.Status, err = uploadMultipart(ctx, client, auth[i], journal, p, item.SegmentBytes)
		} else {
			item.Status, err = upload(ctx, client, p, targets[i].URL+item.Name, auth[i])
		}
		if canceled := ctx.Err(); canceled != nil {
			if err == nil {
				item.Status = "unverified"
			}
			return report, canceled
		}
		if err != nil {
			return report, err
		}
	}
	report.Status = "verified"
	return report, nil
}

func webdavClient(rt http.RoundTripper) *http.Client {
	return &http.Client{
		Transport: rt, Timeout: 2 * time.Hour,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// The local receipt may contain private paths. Its digest keeps them bound
// to the reviewed operation without requiring those paths to fetch a backup.
func publishApproval(report Report, targets []target) (string, error) {
	report.Status = "preview"
	report.Approval = ""
	report.Parts = slices.Clone(report.Parts)
	for i := range report.Parts {
		report.Parts[i].Status = "planned"
	}
	b, err := json.Marshal(struct {
		Action  string
		Targets []target
		Preview Report
	}{"webdav-create-and-verify/v2", targets, report})
	if err != nil {
		return "", errArchive
	}
	return fmt.Sprintf("%x", sha256.Sum256(b)), nil
}
