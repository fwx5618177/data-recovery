package updater

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode"

	"data-recovery/internal/zipstructure"
	"golang.org/x/text/unicode/norm"
)

const (
	maxExpandedPackage = 2 << 30
	maxPackageEntries  = 4096
)

var errArchive = errors.New("更新包格式、路径、权限或展开大小不符合发布规范")

// ExtractPackage verifies the bytes actually used by the unpacker. The
// destination must be a fresh, empty staging directory owned by the caller.
func ExtractPackage(p Pending, dest string) (string, error) {
	if !validPayload(p.SizeBytes, p.SHA256) || !validProduct(p.Product) || p.OS != "windows" && p.OS != "linux" && p.OS != "darwin" {
		return "", errPayload
	}
	src, err := OpenPackage(p)
	if err != nil {
		return "", err
	}
	defer src.Close()
	return extractVerified(p, src, dest)
}

// ValidateReleasePackage exercises the installer's parser before signing.
// It does not consult or modify the local installation or update cache.
func ValidateReleasePackage(name string, asset ReleaseAsset) error {
	if filepath.Base(name) != asset.Name || !validPayload(asset.SizeBytes, asset.SHA256) || !validProduct(asset.Product) ||
		asset.OS != "linux" && asset.OS != "windows" && asset.OS != "darwin" {
		return errPayload
	}
	f, err := payloadOpen(name)
	if err != nil {
		return err
	}
	defer f.Close()
	dir, err := os.MkdirTemp("", "dr-release-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	p := Pending{Product: asset.Product, OS: asset.OS, Arch: asset.Arch, AssetName: asset.Name, SizeBytes: asset.SizeBytes, SHA256: asset.SHA256}
	_, err = extractVerified(p, f, dir)
	return err
}

func extractVerified(p Pending, src *os.File, dest string) (string, error) {
	root, err := payloadDirectory(dest)
	if err != nil {
		return "", err
	}
	defer root.Close()
	empty, err := root.Open(".")
	if err != nil {
		return "", err
	}
	_, err = empty.ReadDir(1)
	_ = empty.Close()
	if err != io.EOF {
		return "", errArchive
	}

	// ZIP readers seek. Snapshot and authenticate one bounded stream before
	// parsing any entry, rather than reopening a mutable package path.
	copyFile, tmp, err := payloadTemp(root)
	if err != nil {
		return "", err
	}
	defer func() { _ = copyFile.Close(); _ = root.Remove(tmp) }()
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(copyFile, h), io.LimitReader(src, p.SizeBytes+1))
	if err != nil || n != p.SizeBytes || !strings.EqualFold(hex.EncodeToString(h.Sum(nil)), p.SHA256) {
		return "", errPayload
	}
	stageName := tmp + ".unpack"
	if err = root.Mkdir(stageName, 0700); err != nil {
		return "", err
	}
	defer func() { _ = root.RemoveAll(stageName) }()
	stage, err := root.OpenRoot(stageName)
	if err != nil {
		return "", err
	}
	defer stage.Close()
	var leaf string
	name := strings.ToLower(p.AssetName)
	switch {
	case strings.HasSuffix(name, ".zip") && (p.Product == "cli" || p.OS == "darwin"):
		leaf, err = extractZip(stage, copyFile, p)
	case strings.HasSuffix(name, ".tar.gz") && p.OS == "linux" && p.Product == "desktop":
		leaf = "DataRecovery"
		err = extractTar(stage, io.NewSectionReader(copyFile, 0, n), leaf)
	case strings.HasSuffix(name, ".exe") && p.OS == "windows", p.OS != "windows" && !strings.HasSuffix(name, ".exe") &&
		!strings.HasSuffix(name, ".zip") && !strings.HasSuffix(name, ".gz") && !strings.HasSuffix(name, ".deb") && !strings.HasSuffix(name, ".rpm") && (p.OS != "darwin" || p.Product == "cli"):
		leaf = executableLeaf(p)
		err = extractRegular(stage, leaf, io.NewSectionReader(copyFile, 0, n), n, true)
	default:
		return "", errArchive
	}
	if err != nil {
		return "", err
	}
	if err = verifyImage(stage, leaf, p); err != nil {
		return "", err
	}
	if err = payloadUnused(root, leaf); err != nil {
		return "", err
	}
	if err = root.Rename(filepath.Join(stageName, leaf), leaf); err != nil {
		return "", err
	}
	return filepath.Join(dest, leaf), nil
}

func executableLeaf(p Pending) string {
	name := "DataRecovery"
	if p.Product == "cli" {
		name = "data-recovery-cli"
	}
	if p.OS == "windows" {
		name += ".exe"
	}
	return name
}

func extractRegular(root *os.Root, name string, r io.Reader, size int64, executable bool) error {
	if size < 0 || size > maxExpandedPackage || executable && size == 0 {
		return errArchive
	}
	if err := root.MkdirAll(filepath.Dir(name), 0700); err != nil {
		return err
	}
	mode := os.FileMode(0600)
	if executable {
		mode = 0700
	}
	f, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	n, err := io.Copy(f, io.LimitReader(r, size+1))
	if err == nil && n != size {
		err = errArchive
	}
	if err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	return err
}

func extractTar(root *os.Root, r io.Reader, leaf string) error {
	src := bufio.NewReader(r)
	gz, err := gzip.NewReader(src)
	if err != nil {
		return errArchive
	}
	defer gz.Close()
	gz.Multistream(false)
	// Include metadata and padding in the decompression bound, including
	// PAX headers that archive/tar consumes before returning the first file.
	bounded := &io.LimitedReader{R: gz, N: maxExpandedPackage + (1 << 20)}
	tr := tar.NewReader(bounded)
	h, err := tr.Next()
	if err != nil || h.Typeflag != tar.TypeReg || h.Name != leaf || h.Linkname != "" || h.Mode&07000 != 0 || h.Size < 1 || h.Size > maxExpandedPackage || len(h.PAXRecords) != 0 {
		return errArchive
	}
	if err = extractRegular(root, leaf, tr, h.Size, true); err != nil {
		return err
	}
	if _, err = tr.Next(); err != io.EOF {
		return errArchive
	}
	// Drain tar's optional zero padding, verify the gzip trailer, and reject
	// a second stream or unbounded trailing data.
	tail, err := io.ReadAll(io.LimitReader(bounded, 65537))
	if err != nil || bounded.N <= 0 || len(tail) > 65536 || len(bytes.Trim(tail, "\x00")) != 0 {
		return errArchive
	}
	if _, err = src.ReadByte(); err != io.EOF {
		return errArchive
	}
	return nil
}

// The release format needs neither a ZIP comment nor ZIP64. Bound the
// directory before archive/zip materializes it.
func packageZip(f *os.File, size int64) (*zip.Reader, error) {
	var end [22]byte
	if size < 22 {
		return nil, errArchive
	}
	if _, err := f.ReadAt(end[:], size-22); err != nil || string(end[:4]) != zipstructure.EOCD || binary.LittleEndian.Uint16(end[20:]) != 0 {
		return nil, errArchive
	}
	n := int(binary.LittleEndian.Uint16(end[10:]))
	if n < 1 || n > maxPackageEntries || binary.LittleEndian.Uint32(end[12:]) > 8<<20 || !zipstructure.ValidRange(f, 0, size) {
		return nil, errArchive
	}
	z, err := zip.NewReader(f, size)
	if err != nil || len(z.File) != n {
		return nil, errArchive
	}
	return z, nil
}

func packageEntry(f *zip.File, seen map[string]bool) (string, error) {
	name := strings.TrimSuffix(f.Name, "/")
	mode := f.Mode()
	if name == "." || !fs.ValidPath(name) || len(name) > 1024 || strings.Count(name, "/") > 32 || strings.ContainsAny(name, `\:*?"<>|`) ||
		strings.IndexFunc(name, unicode.IsControl) >= 0 || !filepath.IsLocal(filepath.FromSlash(name)) || f.Flags&1 != 0 || f.Method != zip.Store && f.Method != zip.Deflate ||
		(mode.Type() != 0 && mode.Type() != os.ModeDir) || mode&(os.ModeSetuid|os.ModeSetgid|os.ModeSticky) != 0 ||
		mode.IsDir() != (name != f.Name) || mode.IsDir() && f.UncompressedSize64 != 0 {
		return "", errArchive
	}
	for c := range strings.SplitSeq(name, "/") {
		if len(c) > 255 || strings.HasSuffix(c, ".") || strings.HasSuffix(c, " ") {
			return "", errArchive
		}
	}
	key := strings.ToLower(norm.NFC.String(name))
	if seen[key] {
		return "", errArchive
	}
	seen[key] = true
	return name, nil
}

func extractZip(root *os.Root, src *os.File, p Pending) (string, error) {
	z, err := packageZip(src, p.SizeBytes)
	if err != nil {
		return "", err
	}
	seen := map[string]bool{}
	var app, binaryName string
	var plist []byte
	var total uint64
	for _, entry := range z.File {
		name, e := packageEntry(entry, seen)
		if e != nil || entry.UncompressedSize64 > maxExpandedPackage-total {
			return "", errArchive
		}
		total += entry.UncompressedSize64
		dir := entry.Mode().IsDir()
		write, executable := false, false
		if p.Product == "cli" {
			if name == executableLeaf(p) && !dir {
				binaryName = name
				write, executable = true, true
			} else if cli := strings.ToLower(path.Base(name)); cli == "data-recovery-cli" || cli == "data-recovery-cli.exe" {
				return "", errArchive
			}
		} else if name != "__MACOSX" && !strings.HasPrefix(name, "__MACOSX/") {
			first, rest, _ := strings.Cut(name, "/")
			if (first != "data-recovery.app" && first != "DataRecovery.app") || app != "" && app != first ||
				!(dir && (rest == "" || rest == "Contents") || strings.HasPrefix(rest, "Contents/")) {
				return "", errArchive
			}
			app = first
			if dir {
				if err = root.MkdirAll(filepath.FromSlash(name), 0700); err != nil {
					return "", err
				}
			} else {
				write = true
				if rest == "Contents/Info.plist" {
					if entry.UncompressedSize64 > 1<<20 {
						return "", errArchive
					}

				}
				if strings.HasPrefix(rest, "Contents/MacOS/") {
					if binaryName != "" || rest != "Contents/MacOS/DataRecovery" && rest != "Contents/MacOS/data-recovery" {
						return "", errArchive
					}
					binaryName = path.Base(name)
					executable = true
				}
			}
		}
		if dir {
			continue
		}
		r, e := entry.Open()
		if e != nil {
			return "", errArchive
		}
		size := int64(entry.UncompressedSize64)
		stream := io.LimitReader(r, size+1)
		switch {
		case !write:
			var n int64
			n, e = io.Copy(io.Discard, stream)
			if n != size {
				e = errArchive
			}
		case app != "" && name == app+"/Contents/Info.plist":
			plist, e = io.ReadAll(stream)
			if e == nil {
				e = extractRegular(root, filepath.FromSlash(name), bytes.NewReader(plist), size, false)
			}
		default:
			e = extractRegular(root, filepath.FromSlash(name), stream, size, executable)
		}
		_ = r.Close()
		if e != nil {
			return "", errArchive
		}
	}
	if binaryName == "" {
		return "", errArchive
	}
	if p.Product == "cli" {
		return binaryName, nil
	}
	if !validBundle(plist, binaryName) {
		return "", errArchive
	}
	return app, nil
}

// Wails emits an XML Info.plist. Inspect top-level key/value pairs only;
// nested dictionaries cannot override the app identity or launch target.
func validBundle(data []byte, executable string) bool {
	type item struct {
		XMLName xml.Name
		Value   string `xml:",chardata"`
	}
	var info struct {
		XMLName xml.Name `xml:"plist"`
		Dicts   []struct {
			Items []item `xml:",any"`
		} `xml:"dict"`
	}
	if xml.Unmarshal(data, &info) != nil || len(info.Dicts) != 1 {
		return false
	}
	items := info.Dicts[0].Items
	if len(items)%2 != 0 {
		return false
	}
	values := map[string]string{}
	for i := 0; i < len(items); i += 2 {
		name, value := items[i], items[i+1]
		if name.XMLName.Local != "key" || name.Value == "" {
			return false
		}
		if _, dup := values[name.Value]; dup {
			return false
		}
		values[name.Value] = ""
		if value.XMLName.Local == "string" {
			values[name.Value] = value.Value
		}
	}
	return values["CFBundleExecutable"] == executable && values["CFBundleIdentifier"] == "com.wails.data-recovery" && values["CFBundlePackageType"] == "APPL"
}

// Reject a signed but mislabelled archive before replacing an executable.
// This is an architecture/type check, not code-signing verification.
func verifyImage(root *os.Root, leaf string, p Pending) error {
	var cpu uint32
	switch p.Arch {
	case "amd64":
		cpu = 0x01000007
	case "arm64":
		cpu = 0x0100000c
	default:
		return errArchive
	}
	if p.Product == "desktop" && p.OS == "darwin" {
		dir := filepath.Join(leaf, "Contents", "MacOS")
		name := "DataRecovery"
		if _, err := root.Lstat(filepath.Join(dir, name)); os.IsNotExist(err) {
			name = "data-recovery"
		}
		leaf = filepath.Join(dir, name)
	}
	f, err := root.Open(leaf)
	if err != nil {
		return err
	}
	defer f.Close()
	var header [64]byte
	if _, err = io.ReadFull(f, header[:]); err != nil {
		return errArchive
	}
	le := binary.LittleEndian
	switch p.OS {
	case "darwin":
		if le.Uint32(header[:]) != 0xfeedfacf || le.Uint32(header[4:]) != cpu || le.Uint32(header[12:]) != 2 {
			return errArchive
		}
	case "linux":
		t, m := le.Uint16(header[16:]), le.Uint16(header[18:])
		if string(header[:7]) != "\x7fELF\x02\x01\x01" || (t != 2 && t != 3) || (p.Arch == "amd64" && m != 62) || (p.Arch == "arm64" && m != 183) {
			return errArchive
		}
	case "windows":
		pos := int64(le.Uint32(header[60:]))
		if string(header[:2]) != "MZ" || pos < 64 || pos > 1<<20 {
			return errArchive
		}
		if _, err = f.ReadAt(header[:26], pos); err != nil {
			return errArchive
		}
		m, flags := le.Uint16(header[4:]), le.Uint16(header[22:])
		if string(header[:4]) != "PE\x00\x00" || flags&0x2002 != 2 || le.Uint16(header[24:]) != 0x20b || (p.Arch == "amd64" && m != 0x8664) || (p.Arch == "arm64" && m != 0xaa64) {
			return errArchive
		}
	default:
		return errArchive
	}
	return nil
}
