// Package netfs provides file-level SMB and NFS access. An ordinary file
// share can expose disk image files, but cannot expose the server's raw disk
// or its unallocated space.
package netfs

import (
	"net/netip"
	"net/url"
	"runtime"
	"strings"
	"unicode"
	"unicode/utf8"
)

// MountAdvice contains instructions only. No network connection is made.
type MountAdvice struct {
	Method string   `json:"method"`
	OS     string   `json:"os"`
	Steps  []string `json:"steps"`
}

// Use literal DNS names or IPv4 addresses, with no port, zone, userinfo,
// escape, or shell syntax. Never include rejected input in an error or hint.
func mountHost(host string) bool {
	if host == "" || len(host) > 253 {
		return false
	}
	if strings.Trim(host, "0123456789.") == "" {
		addr, err := netip.ParseAddr(host)
		return err == nil && addr.Is4()
	}
	for _, label := range strings.Split(host, ".") {
		if label == "" || len(label) > 63 || strings.HasPrefix(label, "-") || strings.HasSuffix(label, "-") {
			return false
		}
		for _, r := range label {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-') {
				return false
			}
		}
	}
	return true
}

func mountComponent(part string, iscsi bool) bool {
	if part == "" || len(part) > 255 || strings.HasPrefix(part, "-") || strings.HasSuffix(part, ".") {
		return false
	}
	for _, r := range part {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' && r != '-' && r != '.' && !(iscsi && r == ':') {
			return false
		}
	}
	return true
}

// SuggestMount accepts an intentionally small subset of share URLs. A
// rejected URL yields an empty list, including for nonempty user info and
// even empty query / fragment delimiters.
func SuggestMount(raw string) []MountAdvice {
	none := []MountAdvice{}
	if len(raw) > 4096 || !utf8.ValidString(raw) || strings.ContainsAny(raw, "@?#%\\") {
		return none
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Opaque != "" {
		return none
	}
	host := u.Host
	if u.Scheme == "nfs" {
		host = strings.TrimSuffix(host, ":")
	} // older UI used nfs://host:/export
	if !mountHost(host) {
		return none
	}
	path := strings.TrimPrefix(u.Path, "/")
	if u.Scheme == "iscsi" && path == "" {
		return iscsiAdvice()
	}
	parts := strings.Split(path, "/")
	for _, p := range parts {
		if !mountComponent(p, u.Scheme == "iscsi") {
			return none
		}
	}
	switch u.Scheme {
	case "smb", "cifs":
		if len(parts) != 1 {
			return none
		}
		share := host + "/" + path
		return []MountAdvice{
			{Method: "macOS Finder", OS: "darwin", Steps: []string{
				"使用只有读取权限的账户，按 Cmd+K 输入 smb://" + share,
				"在 /Volumes 下选择挂载共享中的镜像文件",
			}},
			{Method: "Linux mount", OS: "linux", Steps: []string{
				"核对服务器，确认 /mnt/smb 为空且未挂载，将 YOUR_USER 改为只读账户名",
				"sudo mkdir -p /mnt/smb",
				"sudo mount -t cifs -o ro,nosuid,nodev,noexec,username=YOUR_USER '//" + share + "' /mnt/smb",
				"选择 /mnt/smb 中的镜像文件",
			}},
			{Method: "Windows 资源管理器", OS: "windows", Steps: []string{
				"使用只读账户映射网络驱动器到 " + `\\` + host + `\` + path,
				"选择映射盘中的镜像文件",
			}},
		}
	case "nfs":
		return []MountAdvice{{Method: "Linux mount", OS: "linux", Steps: []string{
			"核对服务器，确认 /mnt/nfs 为空且未挂载",
			"sudo mkdir -p /mnt/nfs",
			"sudo mount -t nfs -o ro,nosuid,nodev,noexec '" + host + ":/" + path + "' /mnt/nfs",
			"选择 /mnt/nfs 中的镜像文件",
		}}}
	case "iscsi":
		if len(parts) == 1 {
			return iscsiAdvice()
		}
	}
	return none
}

func iscsiAdvice() []MountAdvice {
	return []MountAdvice{{Method: "iSCSI initiator", OS: runtime.GOOS, Steps: []string{
		"先由管理员确认目标和只读 LUN，关闭自动挂载，禁止对来源初始化或格式化",
		"通过系统 iSCSI 启动器连接，核对新增设备的标识和容量后再选择来源",
	}}}
}

// IsRemoteURL recognizes protocol prefixes. It does not validate a mount URL.
func IsRemoteURL(s string) bool {
	s = strings.ToLower(s)
	for _, p := range []string{"smb://", "cifs://", "nfs://", "iscsi://", "http://", "https://", "ftp://"} {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}
