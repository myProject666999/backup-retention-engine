package retention

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
)

// journalRecord is one durable journal line. Only deletion intentions are
// journaled; they carry IDs and sources but never backup file paths.
type journalRecord struct {
	Op     string `json:"op"`
	ID     string `json:"id"`
	Source string `json:"source,omitempty"`
}

// Journal is an append-only, file-backed write-ahead log of deletion
// intentions. A deletion is written here before it is attempted, so that after
// a crash every already-announced deletion is finished on reopen even if the
// process died mid-way.
type Journal struct {
	path string
	f    *os.File
	w    *bufio.Writer
}

// OpenJournal opens (creating if needed) the journal at path. Callers own the
// returned Journal and must Close it.
func OpenJournal(path string) (*Journal, error) {
	if dir := filepath.Dir(path); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, err
		}
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	return &Journal{path: path, f: f, w: bufio.NewWriter(f)}, nil
}

// AppendDelete durably records the intention to delete id.
func (j *Journal) AppendDelete(id, source string) error {
	rec := journalRecord{Op: "delete", ID: id, Source: source}
	line, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	line = append(line, '\n')
	if _, err := j.w.Write(line); err != nil {
		return err
	}
	if err := j.w.Flush(); err != nil {
		return err
	}
	return j.f.Sync()
}

// Replay returns every record still held by the journal, in append order.
// Records survive until Reset clears them.
func (j *Journal) Replay() ([]journalRecord, error) {
	if err := j.w.Flush(); err != nil {
		return nil, err
	}
	if _, err := j.f.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	var records []journalRecord
	scanner := bufio.NewScanner(j.f)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}
		var rec journalRecord
		if err := json.Unmarshal(line, &rec); err != nil {
			return nil, err
		}
		records = append(records, rec)
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if _, err := j.f.Seek(0, io.SeekEnd); err != nil {
		return nil, err
	}
	return records, nil
}

// Reset truncates the journal to zero bytes after its records have been
// carried out successfully.
func (j *Journal) Reset() error {
	if err := j.w.Flush(); err != nil {
		return err
	}
	if err := j.f.Truncate(0); err != nil {
		return err
	}
	if _, err := j.f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	j.w.Reset(j.f)
	return j.f.Sync()
}

// Close releases the underlying file.
func (j *Journal) Close() error {
	if err := j.w.Flush(); err != nil {
		_ = j.f.Close()
		return err
	}
	return j.f.Close()
}
