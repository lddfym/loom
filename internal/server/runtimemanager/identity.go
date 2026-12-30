package runtimemanager

import (
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"

	"loom/internal/api/execution"
)

type ownership struct {
	Current string
	Retired map[string]bool
}

// Bind is called before listening. A replaced instance stays retired even
// when both the owner and the Server restart.
func (e *Endpoint) Bind(home string) error {
	if !runtimeName.MatchString(e.name) {
		return errors.New("invalid runtime name")
	}
	dir := filepath.Join(home, "owners")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	e.ownerFile = filepath.Join(dir, e.name+".json")
	b, err := os.ReadFile(e.ownerFile)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var v ownership
	if err = json.Unmarshal(b, &v); err != nil {
		return err
	}
	e.instance = v.Current
	e.retired = v.Retired
	return nil
}
func (e *Endpoint) claim(id string) bool {
	if id == "" {
		return e.ownerFile == "" && e.instance == ""
	}
	if id == e.instance {
		return true
	}
	if e.retired[id] {
		return false
	}
	ids := maps.Clone(e.retired)
	if ids == nil {
		ids = map[string]bool{}
	}
	if e.instance != "" {
		ids[e.instance] = true
	}
	if e.ownerFile != "" {
		f, err := os.CreateTemp(filepath.Dir(e.ownerFile), "claim-")
		if err != nil {
			return false
		}
		defer os.Remove(f.Name())
		err = json.NewEncoder(f).Encode(ownership{id, ids})
		if err == nil {
			err = f.Sync()
		}
		if f.Close() != nil || err != nil || os.Rename(f.Name(), e.ownerFile) != nil {
			return false
		}
	}
	e.instance = id
	e.retired = ids
	return true
}
func (e *Endpoint) StopExecution(id string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.socket != nil {
		e.socket.Send(protocol.Frame{Kind: "interrupt", ID: id})
	}
}
