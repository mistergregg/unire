package store

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

// Kennel was called Unire. A data directory (or an unzipped backup) from
// before the rename has unire.db instead of kennel.db.
const legacyDBFileName = "unire.db"

// legacyCredsVolume is the Docker volume that held the agents' sign-ins
// before the rename. An upgraded install keeps using it, so nobody has to
// sign in again.
const legacyCredsVolume = "unire-creds-claude"

// adoptLegacyDB renames unire.db (and its WAL files) to kennel.db when the
// directory has only the old one. It reports whether it did. The WAL files
// move first, so a start that is cut short part way through finishes the move
// next time without leaving the database apart from its log.
func adoptLegacyDB(dir string) (bool, error) {
	if _, err := os.Stat(filepath.Join(dir, DBFileName)); !errors.Is(err, fs.ErrNotExist) {
		return false, err // kennel.db is there (err nil), or the directory cannot be read
	}
	if _, err := os.Stat(filepath.Join(dir, legacyDBFileName)); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil // a new install
		}
		return false, err
	}
	for _, suffix := range []string{"-wal", "-shm", ""} {
		from := filepath.Join(dir, legacyDBFileName+suffix)
		if _, err := os.Stat(from); errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err := os.Rename(from, filepath.Join(dir, DBFileName+suffix)); err != nil {
			return false, err
		}
	}
	return true, nil
}

// adoptLegacySettings stores the defaults an install from before the rename
// relied on without saving them: the old sign-in volume.
func (s *Store) adoptLegacySettings() error {
	_, err := s.SetSettingIfUnset("sandbox_creds_volume", legacyCredsVolume)
	return err
}
