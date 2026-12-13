package volumeload

import (
	"bytes"
	"context"
	"encoding/xml"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

var darwinDisk = regexp.MustCompile(`^(disk[0-9]+)(?:s[0-9]+)*$`)

func resolvePlatform(ctx context.Context, dir string, _ os.FileInfo) (source, error) {
	var st unix.Statfs_t
	if unix.Statfs(dir, &st) != nil {
		return source{}, errUnavailable
	}
	volume, ok := strings.CutPrefix(unix.ByteSliceToString(st.Mntfromname[:]), "/dev/")
	parts := darwinDisk.FindStringSubmatch(volume)
	if !ok || parts == nil {
		return source{}, errUnavailable
	}
	device := parts[1]
	if strings.EqualFold(unix.ByteSliceToString(st.Fstypename[:]), "apfs") {
		// The final argument restricts diskutil to the mounted container.
		// Never use unfiltered "apfs list" or guess disk0 for an APFS volume.
		plist, err := diskutil(ctx, "apfs", "list", "-plist", device)
		if err != nil {
			return source{}, errUnavailable
		}
		device, err = singleAPFSStore(plist, device)
		if err != nil {
			return source{}, err
		}
	}
	var bus string
	if info, e := diskutil(ctx, "info", "-plist", device); e == nil {
		if values := plistValues(info, "BusProtocol"); len(values) == 1 {
			bus = values[0]
		}
	}
	return source{key: device, device: device, bus: bus, scope: "device", measure: func(ctx context.Context) (Reading, error) {
		cmd := exec.CommandContext(ctx, "/usr/sbin/iostat", "-d", "-n", "1", "-w", "1", "-c", "2", device)
		cmd.Env = []string{"LC_ALL=C", "PATH=/bin:/usr/bin:/usr/sbin"}
		cmd.WaitDelay = 250 * time.Millisecond
		data, err := cmd.Output()
		if err != nil {
			return Reading{}, errUnavailable
		}
		return darwinRate(string(data), device)
	}}, nil
}

func diskutil(ctx context.Context, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "/usr/sbin/diskutil", args...)
	cmd.WaitDelay = 250 * time.Millisecond
	return cmd.Output()
}

// Property lists returned by diskutil are XML dictionaries. Limit extraction
// to explicitly named keys and avoid treating APFS volume IDs as backing disks.
func plistValues(data []byte, wanted string) []string {
	if len(data) > 4<<20 {
		return nil
	}
	dec := xml.NewDecoder(bytes.NewReader(data))
	var out []string
	var key string
	var stores struct {
		Entries []struct {
			Raw []byte `xml:",innerxml"`
		} `xml:"dict"`
	}
	for {
		token, e := dec.Token()
		if e == io.EOF {
			return out
		}
		if e != nil {
			return nil
		}
		start, ok := token.(xml.StartElement)
		if !ok {
			continue
		}
		if start.Name.Local == "key" {
			if dec.DecodeElement(&key, &start) != nil {
				return nil
			}
			continue
		}
		if key == wanted {
			switch start.Name.Local {
			case "string":
				var value string
				if dec.DecodeElement(&value, &start) != nil {
					return nil
				}
				out = append(out, value)
			case "array":
				if wanted != "PhysicalStores" || dec.DecodeElement(&stores, &start) != nil {
					return nil
				}
				for _, entry := range stores.Entries {
					values := plistValues(entry.Raw, "DeviceIdentifier")
					if len(values) != 1 {
						return nil
					}
					out = append(out, values[0])
				}
			}
		}
		key = ""
	}
}

func singleAPFSStore(data []byte, container string) (string, error) {
	refs := plistValues(data, "ContainerReference")
	stores := plistValues(data, "PhysicalStores")
	if len(refs) != 1 || refs[0] != container || len(stores) != 1 {
		return "", errUnavailable
	}
	parts := darwinDisk.FindStringSubmatch(stores[0])
	if parts == nil {
		return "", errUnavailable
	}
	return parts[1], nil
}
