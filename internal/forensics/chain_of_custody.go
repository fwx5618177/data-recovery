package forensics

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

// Custody records hashes relative to the selected recovery directory.
// Automatic exports use a private per-run subdirectory for the evidence files.
type Custody struct {
	ToolName       string        `json:"toolName"`
	ToolVersion    string        `json:"toolVersion"`
	OperatorUser   string        `json:"operatorUser"`
	OS             string        `json:"os"`
	Arch           string        `json:"arch"`
	StartedAt      time.Time     `json:"startedAt"`
	CompletedAt    time.Time     `json:"completedAt"`
	SourceDevice   string        `json:"sourceDevice"`
	SourceSize     int64         `json:"sourceSize,omitempty"`
	SourceSHA256   string        `json:"sourceSHA256,omitempty"`
	EvidenceDir    string        `json:"evidenceDir,omitempty"`
	OutputFiles    []CustodyFile `json:"outputFiles"`
	ManifestSHA256 string        `json:"manifestSHA256"`
}

type CustodyFile struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// Never truncate previous evidence or follow a link in place of a new file.
// A failed write, flush or close must reach the task owner.
func writeExclusive(root *os.Root, name string, write func(io.Writer) error) error {
	f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	err = write(f)
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return fmt.Errorf("写入 %s 失败: %w", name, err)
	}
	return nil
}

func writeBytes(root *os.Root, name string, data []byte) error {
	return writeExclusive(root, name, func(w io.Writer) error {
		_, err := w.Write(data)
		return err
	})
}

// Only hash regular files inside the selected root. Check the same open file
// before and after reading to catch an edit while the digest is calculated.
func hashFile(root *os.Root, rel string) (CustodyFile, error) {
	var file CustodyFile
	if !filepath.IsLocal(rel) {
		return file, fmt.Errorf("文件位于恢复目录之外: %s", rel)
	}
	info, err := root.Lstat(rel)
	if err != nil {
		return file, err
	}
	if !info.Mode().IsRegular() {
		return file, fmt.Errorf("无法为非普通文件建立保管链: %s", rel)
	}
	f, err := root.Open(rel)
	if err != nil {
		return file, err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return file, fmt.Errorf("打开文件时内容已替换: %s", rel)
	}
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return file, err
	}
	after, err := f.Stat()
	if err != nil {
		return file, err
	}
	if !os.SameFile(info, after) || info.Size() != n || after.Size() != n || !after.ModTime().Equal(info.ModTime()) {
		return file, fmt.Errorf("哈希计算期间文件发生变化: %s", rel)
	}
	return CustodyFile{Path: rel, Size: n, SHA256: hex.EncodeToString(h.Sum(nil))}, nil
}

// BuildAndWrite is the manual, explicitly requested directory walk.
// Automated recovery must only read the files written by its own task.
func BuildAndWrite(outputDir string, c Custody) (string, error) {
	root, err := os.OpenRoot(outputDir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	var files []CustodyFile
	err = fs.WalkDir(root.FS(), ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || path == "custody.json" {
			return err
		}
		f, err := hashFile(root, filepath.FromSlash(path))
		if err != nil {
			return err
		}
		files = append(files, f)
		return nil
	})
	if err != nil {
		return "", err
	}
	_, err = writeManifest(root, c, files)
	if err != nil {
		return "", err
	}
	return filepath.Join(outputDir, "custody.json"), nil
}

func hashPaths(root *os.Root, paths []string) ([]CustodyFile, error) {
	files := make([]CustodyFile, 0, len(paths))
	for _, p := range paths {
		if p == "" {
			continue
		}
		rel, err := filepath.Rel(root.Name(), p)
		if err != nil {
			return nil, err
		}
		f, err := hashFile(root, rel)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		files = append(files, f)
	}
	return files, nil
}

// BuildAndWriteFromPaths retains the manual tool's ability to skip already
// deleted files. Automatic recovery uses strict mode to reject missing results.
func BuildAndWriteFromPaths(outputDir string, c Custody, paths []string) (string, error) {
	root, err := os.OpenRoot(outputDir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	files, err := hashPaths(root, paths)
	if err != nil {
		return "", err
	}
	if _, err := writeManifest(root, c, files); err != nil {
		return "", err
	}
	return filepath.Join(outputDir, "custody.json"), nil
}

func manifestDigest(c Custody) (string, error) {
	c.ManifestSHA256 = ""
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return "", err
	}
	hash := sha256.Sum256(data)
	return hex.EncodeToString(hash[:]), nil
}

func writeManifest(root *os.Root, c Custody, files []CustodyFile) (Custody, error) {
	c.OS, c.Arch = runtime.GOOS, runtime.GOARCH
	if c.OperatorUser == "" {
		c.OperatorUser = os.Getenv("USER")
		if c.OperatorUser == "" {
			c.OperatorUser = os.Getenv("USERNAME")
		}
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	c.OutputFiles = files
	c.CompletedAt = time.Now().UTC()
	if c.StartedAt.IsZero() {
		c.StartedAt = c.CompletedAt
	}
	digest, err := manifestDigest(c)
	if err != nil {
		return c, err
	}
	c.ManifestSHA256 = digest
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return c, err
	}
	if err := writeBytes(root, "custody.json", data); err != nil {
		return c, err
	}
	return c, writePlist(root, c)
}

func BuildSignAndWrite(outputDir string, c Custody) (string, error) {
	if _, err := BuildAndWrite(outputDir, c); err != nil {
		return "", err
	}
	return signExistingCustody(outputDir)
}

func BuildSignAndWriteFromPaths(outputDir string, c Custody, paths []string) (string, error) {
	if _, err := BuildAndWriteFromPaths(outputDir, c, paths); err != nil {
		return "", err
	}
	return signExistingCustody(outputDir)
}

func signExistingCustody(outputDir string) (string, error) {
	root, err := os.OpenRoot(outputDir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	c, err := readManifest(root)
	if err != nil {
		return "", err
	}
	if _, err := writeSigned(root, c, nil); err != nil {
		return "", err
	}
	return filepath.Join(outputDir, "custody.signed.json"), nil
}

func writeSigned(root *os.Root, c Custody, tsa []string) (*SignedCustody, error) {
	signed, err := SignCustody(c, nil, tsa)
	if err != nil {
		return nil, err
	}
	out, err := json.MarshalIndent(signed, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := VerifySignedCustody(out); err != nil {
		return nil, err
	}
	return signed, writeBytes(root, "custody.signed.json", out)
}

// A recovery is local by default. The server receives a digest and a nonce
// only if the operator explicitly requested an external timestamp.
func timestampConfig() ([]string, error) {
	endpoint := strings.TrimSpace(os.Getenv("DATA_RECOVERY_TSA_URL"))
	if endpoint == "" {
		return []string{}, nil
	}
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" || u.RawQuery != "" {
		return nil, errors.New("DATA_RECOVERY_TSA_URL 需要不含身份凭据和查询参数的 HTTPS 地址")
	}
	return []string{endpoint}, nil
}

// WriteRecoveryEvidence reserves an exclusive directory per run. Keep both
// roots open throughout, avoiding directory walks and path-based reopens.
// Each expected file carries its original output path and write-time SHA-256.
func WriteRecoveryEvidence(outputDir string, c Custody, expected []CustodyFile) (string, error) {
	root, err := os.OpenRoot(outputDir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	return WriteEvidenceInRoot(root, c, expected)
}

// WriteEvidenceInRoot keeps the same parent handle used to read the manifest.
func WriteEvidenceInRoot(root *os.Root, c Custody, expected []CustodyFile) (string, error) {
	outputDir := root.Name()
	tsa, err := timestampConfig()
	if err != nil {
		return "", err
	}
	files := make([]CustodyFile, 0, len(expected))
	seen := make(map[string]bool, len(expected))
	for _, expectedFile := range expected {
		rel, err := filepath.Rel(outputDir, expectedFile.Path)
		if err != nil {
			return "", err
		}
		if seen[rel] || len(expectedFile.SHA256) != 64 {
			return "", fmt.Errorf("重复的文件路径或无效的 SHA-256: %s", rel)
		}
		seen[rel] = true
		f, err := hashFile(root, rel)
		if err != nil {
			return "", err
		}
		if f.SHA256 != expectedFile.SHA256 {
			return "", fmt.Errorf("文件与恢复时的 SHA-256 不一致: %s", rel)
		}
		files = append(files, f)
	}
	c.EvidenceDir = "evidence-" + time.Now().UTC().Format("20060102-150405-") + rand.Text()
	if err := root.Mkdir(c.EvidenceDir, 0700); err != nil {
		return "", err
	}
	dir, err := root.OpenRoot(c.EvidenceDir)
	if err != nil {
		return "", err
	}
	defer dir.Close()
	path := filepath.Join(outputDir, c.EvidenceDir)
	c, err = writeManifest(dir, c, files)
	if err != nil {
		return path, err
	}
	signed, err := writeSigned(dir, c, tsa)
	if err != nil {
		return path, err
	}
	if err := generateHTML(dir); err != nil {
		return path, err
	}
	if err := bundleEvidence(dir); err != nil {
		return path, err
	}
	if len(tsa) > 0 && signed.TSAResponseB64 == "" {
		return path, errors.New("已生成本地签名包，未获取请求的外部时间戳")
	}
	return path, nil
}

func readManifest(root *os.Root) (Custody, error) {
	var c Custody
	data, err := root.ReadFile("custody.json")
	if err != nil {
		return c, err
	}
	if err := json.Unmarshal(data, &c); err != nil {
		return c, err
	}
	digest, err := manifestDigest(c)
	if err != nil {
		return c, err
	}
	if digest != c.ManifestSHA256 {
		return c, errors.New("保管链未通过 SHA-256 完整性校验")
	}
	return c, nil
}

// VerifyCustody verifies every listed file. Automatic evidence directories
// must be signed and refer to their own name, never to an arbitrary path.
func VerifyCustody(outputDir string) ([]error, error) {
	path, err := filepath.Abs(outputDir)
	if err != nil {
		return nil, err
	}
	parent, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	defer parent.Close()
	name, err := filepath.Rel(parent.Name(), path)
	if err != nil {
		return nil, err
	}
	v, err := VerifyDirectory(parent, name)
	return v.Problems, err
}

type Verification struct {
	Files             int
	SignatureVerified bool
	Problems          []error
}

// VerifyDirectory checks the selected direct child using its already opened
// parent for recovered files. Never take a parent path from untrusted JSON.
func VerifyDirectory(parent *os.Root, name string) (Verification, error) {
	var v Verification
	if !filepath.IsLocal(name) || filepath.Base(name) != name {
		return v, errors.New("无效的取证目录名")
	}
	st, err := parent.Lstat(name)
	if err != nil {
		return v, err
	}
	if !st.IsDir() {
		return v, errors.New("请选择包含 custody.json 的取证目录")
	}
	root, err := parent.OpenRoot(name)
	if err != nil {
		return v, err
	}
	defer root.Close()
	info, err := root.Stat(".")
	if err != nil || !os.SameFile(st, info) {
		return v, errors.New("取证目录发生变化")
	}
	c, err := readManifest(root)
	if err != nil {
		return v, err
	}
	raw, err := root.ReadFile("custody.signed.json")
	if err == nil {
		if err := VerifySignedCustody(raw); err != nil {
			return v, err
		}
		var signed SignedCustody
		if err := json.Unmarshal(raw, &signed); err != nil || signed.ManifestSHA256 != c.ManifestSHA256 {
			return v, errors.New("签名与保管链清单不一致")
		}
		v.SignatureVerified = true
	} else if c.EvidenceDir != "" || !errors.Is(err, os.ErrNotExist) {
		return v, err
	}
	files := root
	if c.EvidenceDir != "" {
		if !strings.HasPrefix(c.EvidenceDir, "evidence-") || name != c.EvidenceDir {
			return v, errors.New("取证目录已改名，请还原后重试")
		}
		files = parent
	}
	v.Files = len(c.OutputFiles)
	for _, record := range c.OutputFiles {
		got, err := hashFile(files, record.Path)
		if err != nil {
			v.Problems = append(v.Problems, fmt.Errorf("文件 %s: %w", record.Path, err))
		} else if got.SHA256 != record.SHA256 || got.Size != record.Size {
			v.Problems = append(v.Problems, fmt.Errorf("文件 %s 的 SHA-256 或大小不匹配", record.Path))
		}
	}
	return v, nil
}
