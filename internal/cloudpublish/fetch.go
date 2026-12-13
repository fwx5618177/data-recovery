package cloudpublish

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"data-recovery/internal/storageplan"
	"data-recovery/internal/strictjson"
)

// FetchRequest accepts only local paths. Remote destinations come from the
// reviewed configuration and must match the stored publication receipt.
type FetchRequest struct {
	Receipt, Config, Output, Approval string
	Numbers                           []int
	Password                          []byte `json:"-"`
}

type FetchReport struct {
	ArchiveID       string   `json:"archiveId"`
	RequiredParts   int      `json:"requiredParts"`
	ReceiptSHA256   string   `json:"receiptSha256"`
	PublishApproval string   `json:"publishApproval"`
	OutputBinding   string   `json:"outputBinding"`
	Approval        string   `json:"approval"`
	Status          string   `json:"status"`
	Parts           []Object `json:"parts"`
}

var (
	errReceipt     = errors.New("发布回执无效，或回执与原云端配置、审批摘要不匹配")
	errSelection   = errors.New("请选择满足恢复门槛且发布时已核实的不同分片编号")
	errDestination = errors.New("请使用已审阅的全新本地下载目录，检查父目录、权限和可用空间")
	errFetched     = errors.New("下载的分片未通过归档认证，请核对口令、回执和分片完整性")
)

func lowerHex(s string, length int) bool {
	if len(s) != length || s != strings.ToLower(s) {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

func published(status string) bool { return status == "verified" || status == "already_verified" }

func decodeReceipt(b []byte, targets []target) (Report, error) {
	var r Report
	var parts []json.RawMessage
	fields := map[string]any{
		"archiveId": &r.ArchiveID, "archiveSha256": &r.ArchiveSHA256, "requiredParts": &r.RequiredParts,
		"approval": &r.Approval, "status": &r.Status, "parts": &parts,
	}
	var keys map[string]json.RawMessage
	if json.Unmarshal(b, &keys) != nil {
		return Report{}, errReceipt
	}
	_, multipart := keys["stateBinding"]
	if multipart {
		fields["stateBinding"] = &r.StateBinding
	}
	if !strictjson.Object(b, fields) || multipart && !lowerHex(r.StateBinding, 64) || len(parts) != 3 || !lowerHex(r.ArchiveID, 32) || !lowerHex(r.ArchiveSHA256, 64) ||
		r.RequiredParts != 2 && r.RequiredParts != 3 || r.Status != "verified" && r.Status != "incomplete" {
		return Report{}, errReceipt
	}
	failed, hasS3 := false, false
	for i, raw := range parts {
		var p Object
		fields := map[string]any{
			"number": &p.Number, "host": &p.Host, "object": &p.Name, "bytes": &p.Bytes,
			"sha256": &p.SHA256, "targetSha256": &p.TargetSHA256, "status": &p.Status,
		}
		if targets[i].S3 != nil {
			fields["protocol"] = &p.Protocol
			hasS3 = true
			if multipart {
				fields["segmentBytes"] = &p.SegmentBytes
			}
		}
		if !strictjson.Object(raw, fields) || p.Number != i+1 || p.Host != targets[i].Host || p.Name != fmt.Sprintf("%s-part-%d.dr3", r.ArchiveID, i+1) ||
			p.Bytes < 1 || p.Bytes > 1<<52 || !lowerHex(p.SHA256, 64) ||
			p.TargetSHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte(targets[i].URL+p.Name))) {
			return Report{}, errReceipt
		}
		if targets[i].S3 != nil && (p.Protocol != "s3" || p.Bytes > s3MaxObject ||
			!multipart && p.Bytes > s3Limit || multipart && p.SegmentBytes != segmentSize(p.Bytes)) {
			return Report{}, errReceipt
		}
		// An interrupted publication can still provide two authenticated
		// objects for a redundant archive. Never request an unverified part.
		switch {
		case failed && p.Status == "planned":
		case !failed && published(p.Status):
		case !failed && (p.Status == "blocked" || p.Status == "unverified"):
			failed = true
		default:
			return Report{}, errReceipt
		}
		r.Parts = append(r.Parts, p)
	}
	approval, err := publishApproval(r, targets)
	if err != nil || multipart && !hasS3 || approval != r.Approval || failed != (r.Status == "incomplete") {
		return Report{}, errReceipt
	}
	return r, nil
}

func selectParts(receipt Report, numbers []int) ([]Object, error) {
	if len(numbers) == 0 {
		numbers = []int{1, 2, 3}
	}
	if len(numbers) < receipt.RequiredParts || len(numbers) > 3 {
		return nil, errSelection
	}
	numbers = slices.Sorted(slices.Values(numbers))
	var parts []Object
	for i, n := range numbers {
		if n < 1 || n > 3 || i > 0 && numbers[i-1] == n || !published(receipt.Parts[n-1].Status) {
			return nil, errSelection
		}
		p := receipt.Parts[n-1]
		p.Status = "planned"
		parts = append(parts, p)
	}
	return parts, nil
}

func reviewFetch(req FetchRequest, targets []target) (*FetchReport, string, error) {
	b, err := readDocument(req.Receipt)
	if err != nil {
		return nil, "", errReceipt
	}
	receipt, err := decodeReceipt(b, targets)
	if err != nil {
		return nil, "", err
	}
	parts, err := selectParts(receipt, req.Numbers)
	if err != nil {
		return nil, "", err
	}
	if !localPath(req.Output) {
		return nil, "", errDestination
	}
	dir, binding, err := storageplan.PreviewDestination(req.Output)
	if err != nil {
		return nil, "", errDestination
	}
	report := &FetchReport{ArchiveID: receipt.ArchiveID, RequiredParts: receipt.RequiredParts, ReceiptSHA256: fmt.Sprintf("%x", sha256.Sum256(b)),
		PublishApproval: receipt.Approval, OutputBinding: binding, Status: "preview", Parts: parts}
	data, err := json.Marshal(struct {
		Action  string
		Preview *FetchReport
	}{"webdav-fetch-and-verify/v1", report})
	if err != nil {
		return nil, "", errReceipt
	}
	report.Approval = fmt.Sprintf("%x", sha256.Sum256(data))
	return report, dir, nil
}

// Fetch previews without network, credentials or writes when Approval is
// empty. Approved downloads create only new encrypted files and authenticate
// the reconstructed archive without extracting plaintext.
func Fetch(ctx context.Context, req FetchRequest) (*FetchReport, error) {
	return fetch(ctx, req, transport(), os.Getenv)
}

func fetch(ctx context.Context, req FetchRequest, rt http.RoundTripper, env func(string) string) (*FetchReport, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	targets, err := loadTargets(req.Config)
	if err != nil {
		return nil, err
	}
	report, dir, err := reviewFetch(req, targets)
	if err != nil {
		return nil, err
	}
	if req.Approval == "" && len(req.Password) == 0 {
		return report, nil
	}
	if req.Approval != report.Approval || len(req.Password) < 12 || len(req.Password) > 1024 {
		return nil, errors.New("需要有效归档口令及本次下载预览生成的审批摘要")
	}
	auth, err := credentials(report.Parts, targets, env)
	if err != nil {
		return nil, err
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	root, err := storageplan.CreateDestination(dir, report.OutputBinding)
	if err != nil {
		return nil, errDestination
	}
	defer root.Close()
	report.Status = "incomplete"
	client := webdavClient(rt)
	defer client.CloseIdleConnections()
	var dirs []string
	for i := range report.Parts {
		if err = ctx.Err(); err != nil {
			return report, err
		}
		item := &report.Parts[i]
		name := fmt.Sprintf("part-%d", item.Number)
		endpoint := targets[item.Number-1].URL + item.Name
		if err = download(ctx, client, root, name, endpoint, auth[i], *item); err != nil {
			item.Status = "unverified"
			if ctx.Err() != nil {
				return report, ctx.Err()
			}
			return report, err
		}
		item.Status = "downloaded"
		dirs = append(dirs, filepath.Join(dir, name))
	}
	actual, err := storageplan.Verify(ctx, dirs, req.Password)
	if ctx.Err() != nil {
		return report, ctx.Err()
	}
	if err != nil || actual.ID != report.ArchiveID || actual.RequiredParts != report.RequiredParts || len(actual.Parts) != len(report.Parts) {
		return report, errFetched
	}
	for i, p := range actual.Parts {
		item := report.Parts[i]
		if p.Number != item.Number || p.Bytes != item.Bytes || p.SHA256 != item.SHA256 {
			return report, errFetched
		}
	}
	report.Status = "verified"
	for i := range report.Parts {
		report.Parts[i].Status = "verified"
	}
	return report, nil
}

func download(ctx context.Context, c *http.Client, root *os.Root, name, endpoint string, auth authorization, item Object) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err := root.Mkdir(name, 0700); err != nil {
		return errDestination
	}
	f, err := root.OpenFile(filepath.Join(name, "archive.dr3"), os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	if err != nil {
		return errDestination
	}
	found, err := readObject(ctx, c, endpoint, auth, storageplan.Part{Bytes: item.Bytes, SHA256: item.SHA256}, f)
	if err != nil || !found {
		_ = f.Close()
		if err == nil {
			return errRemote
		}
		return err
	}
	syncErr := f.Sync()
	if err = f.Close(); err != nil || syncErr != nil {
		return errDestination
	}
	// The transport may have buffered a complete response before cancellation.
	// Commit the downloaded status only after the final local write succeeds
	// and the caller still wants the result.
	return ctx.Err()
}
