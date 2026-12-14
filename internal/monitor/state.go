package monitor

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

// state survives restarts so a restart neither re-announces a known release
// nor re-reports duty events it already sent.
type state struct {
	Release   string `json:"release,omitempty"`
	LastBlock uint64 `json:"last_block,omitempty"`
	// Deployment is the newest published deployment already announced.
	Deployment string `json:"deployment,omitempty"`
}

func loadState(path string) (state, error) {
	var s state
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	return s, json.Unmarshal(raw, &s)
}

// save writes atomically: a crash mid-write leaves the old file intact.
func (s state) save(path string) error {
	raw, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".genduty-state-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(raw); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
