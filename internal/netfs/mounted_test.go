package netfs

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestSuggestMountRejectsUnsafeInput(t *testing.T) {
	for _, u := range []string{
		"", "smb://", "smb://server", "smb://server/", "smb://user:password@server/share", "smb://user@server/share", "smb://@server/share",
		"smb://server/share?", "smb://server/share?password=secret", "smb://server/share#", "smb://server/share#tag",
		"nfs://server/export;echo", "nfs://server/path%3b", "nfs://server/../root", "nfs://server/./root",
		"nfs://server//root", "nfs://host/export\r\nhello", "nfs://server/\u202Ename",
		"cifs://server/--bind", "cifs://server/a b", "smb://server/te'st", "smb://server/share\\x", "smb://server/share$",
		"nfs://-server/export", "nfs://10.999.2.2/export", "nfs://a..b/export", "nfs://host:2049/export", "nfs://host::/export",
		"smb://host:445/share", "smb://host:xxx/share", "smb://host/share/folder", "smb://server/share|cat", "smb://server/$(echo)",
		"iscsi://user:password@host/example", "iscsi://server/target&cmd", "https://host/share", "file:///mnt/share",
	} {
		if adv := SuggestMount(u); len(adv) != 0 {
			t.Errorf("unexpected instructions for %q: %+v", u, adv)
		}
	}
}

func TestSuggestMountCanonicalPaths(t *testing.T) {
	for _, u := range []string{"SMB://nas.local/数据", "cifs://nas.local/数据"} {
		got := SuggestMount(u)
		if len(got) != 3 || !strings.Contains(got[0].Steps[0], "smb://nas.local/数据") ||
			!strings.Contains(got[1].Steps[2], "ro,nosuid,nodev,noexec") ||
			!strings.Contains(got[1].Steps[2], "'//nas.local/数据'") ||
			!strings.Contains(got[2].Steps[0], `\\nas.local\数据`) {
			t.Errorf("%s: %+v", u, got)
		}
	}
	for _, u := range []string{"nfs://10.0.0.1/shares/backup", "nfs://10.0.0.1:/shares/backup"} {
		got := SuggestMount(u)
		if len(got) != 1 || !strings.Contains(got[0].Steps[2], "'10.0.0.1:/shares/backup'") || !strings.Contains(got[0].Steps[2], "-o ro,") {
			t.Errorf("%s: %+v", u, got)
		}
	}
	if got := SuggestMount("iscsi://server/iqn.2024-01.example:disk"); len(got) != 1 {
		t.Fatal(got)
	}
}

func TestMappedDrivesDoesNotProbeUnassignedLetters(t *testing.T) {
	var seen []string
	got := mappedDrives(1<<2|1<<23|1<<25, func(path string) bool {
		seen = append(seen, path)
		return path != `C:\`
	})
	if !slices.Equal(seen, []string{`C:\`, `X:\`, `Z:\`}) || !slices.Equal(got, []string{`X:\`, `Z:\`}) {
		t.Fatal(got, seen)
	}
}

func TestMountedSharesExcludeLocalVolumes(t *testing.T) {
	fixture := `1 2 3:4 / /mnt/disk ro - ext4 /dev/fake ro
1 2 3:4 / /mnt/a\040b ro - cifs //host/path ro
1 2 3:4 / /media/user/nas ro - nfs4 host:/path ro
1 2 3:4 / /outside ro - nfs host:/path ro
1 2 3:4 / /media/usb ro - exfat /dev/other ro
bad
`
	if got := linuxShares(strings.NewReader(fixture)); !slices.Equal(got, []string{"/mnt/a b", "/media/user/nas"}) {
		t.Fatal(got)
	}
	if !networkType("smbfs") || networkType("apfs") {
		t.Fatal("macOS mount classification")
	}
}

func TestImagesOnMountsOnlyListsRegularChildren(t *testing.T) {
	dir := t.TempDir()
	child := filepath.Join(dir, "folder.img")
	if err := os.Mkdir(child, 0700); err != nil {
		t.Fatal(err)
	}
	real := filepath.Join(dir, "disk.IMG")
	for _, path := range []string{real, filepath.Join(child, "nested.img"), filepath.Join(dir, "note.txt"), filepath.Join(dir, "\u202ehidden.raw")} {
		if err := os.WriteFile(path, []byte("test data"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "empty.dmg"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	_ = os.Symlink(real, filepath.Join(dir, "alias.dd"))
	alias := filepath.Join(filepath.Dir(dir), filepath.Base(dir)+"-link")
	if err := os.Symlink(dir, alias); err == nil {
		t.Cleanup(func() { _ = os.Remove(alias) })
	}
	got := imagesOnMounts([]string{dir, dir, alias})
	if !slices.Equal(got, []string{real}) {
		t.Fatal(got)
	}
}
