package store

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

// unireDataDir makes a data directory the way Unire left it: unire.db with a
// setting in it.
func unireDataDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetSetting("theme", "dark"); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if err := os.Rename(filepath.Join(dir, DBFileName), filepath.Join(dir, legacyDBFileName)); err != nil {
		t.Fatal(err)
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		if _, err := os.Stat(filepath.Join(dir, DBFileName+suffix)); err == nil {
			if err := os.Rename(filepath.Join(dir, DBFileName+suffix), filepath.Join(dir, legacyDBFileName+suffix)); err != nil {
				t.Fatal(err)
			}
		}
	}
	return dir
}

func TestADataDirectoryFromUnireKeepsItsData(t *testing.T) {
	dir := unireDataDir(t)
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if v, ok, _ := s.Setting("theme"); !ok || v != "dark" {
		t.Fatalf("setting from unire.db: got %q, %v", v, ok)
	}
	if v, _, _ := s.Setting("sandbox_creds_volume"); v != legacyCredsVolume {
		t.Fatalf("sign-in volume: got %q, want %q so nobody signs in again", v, legacyCredsVolume)
	}
	if _, err := os.Stat(filepath.Join(dir, legacyDBFileName)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("unire.db should have been moved: %v", err)
	}
}

func TestASavedSignInVolumeIsKept(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	_ = s.SetSetting("sandbox_creds_volume", "my-volume")
	s.Close()
	_ = os.Rename(filepath.Join(dir, DBFileName), filepath.Join(dir, legacyDBFileName))
	s, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if v, _, _ := s.Setting("sandbox_creds_volume"); v != "my-volume" {
		t.Fatalf("got %q, want the volume the owner chose", v)
	}
}

func TestANewInstallGetsNoOldNames(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if v, ok, _ := s.Setting("sandbox_creds_volume"); ok {
		t.Fatalf("a new install should use the new default, got %q", v)
	}
}

func TestKennelDBWinsOverALeftoverUnireDB(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	_ = s.SetSetting("theme", "light")
	s.Close()
	if err := os.WriteFile(filepath.Join(dir, legacyDBFileName), []byte("not a database"), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if v, _, _ := s.Setting("theme"); v != "light" {
		t.Fatalf("got %q: kennel.db should be used as it is", v)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, legacyDBFileName)); string(b) != "not a database" {
		t.Fatal("the leftover unire.db should be left alone")
	}
}
