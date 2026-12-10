package demand

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// snapshot is the file format: the raw response and when it was fetched.
type snapshot struct {
	FetchedAt time.Time       `json:"fetched_at"`
	Body      json.RawMessage `json:"body"`
}

// writeSnapshot writes the snapshot to a dot-prefixed temp file in the same
// directory and renames it into place.
func writeSnapshot(path string, body []byte, fetchedAt time.Time) error {
	data, err := json.Marshal(snapshot{FetchedAt: fetchedAt, Body: body})
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+"-*")
	if err != nil {
		return err
	}
	_, err = tmp.Write(data)
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		os.Remove(tmp.Name())
		return err
	}
	return nil
}

func readSnapshot(path string) (Shares, time.Time, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Shares{}, time.Time{}, err
	}
	var snap snapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return Shares{}, time.Time{}, fmt.Errorf("decoding snapshot %s: %w", path, err)
	}
	if snap.FetchedAt.IsZero() || len(snap.Body) == 0 {
		return Shares{}, time.Time{}, fmt.Errorf("snapshot %s has no fetched_at or body", path)
	}
	shares, err := Parse(bytes.NewReader(snap.Body))
	if err != nil {
		return Shares{}, time.Time{}, fmt.Errorf("snapshot %s: %w", path, err)
	}
	return shares, snap.FetchedAt, nil
}
