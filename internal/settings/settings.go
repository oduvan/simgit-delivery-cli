// Package settings keeps what the CLI remembers between two calls: for each server the access key
// and the city the player works in. It is one file, and only its player can read it.
package settings

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// Server is what is kept for one server. A key belongs to the server that made it, so it is never
// kept anywhere else.
type Server struct {
	Key  string `json:"key,omitempty"`
	City string `json:"city,omitempty"` // its id
}

// Settings is the whole file. The name of a server is its address, such as https://delivery.simgit.io.
type Settings struct {
	Servers map[string]Server `json:"servers"`
	path    string
}

// Path is where the file is, in the folder the system has for the settings of a program.
func Path() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "delivery", "settings.json"), nil
}

// Load reads the file. No file is the same as an empty one.
func Load(path string) (*Settings, error) {
	s := &Settings{Servers: map[string]Server{}, path: path}
	text, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	// The text of the file never goes into an error: it holds keys.
	if json.Unmarshal(text, s) != nil {
		return nil, fmt.Errorf("the settings in %s cannot be read. Remove the file and sign in again", path)
	}
	if s.Servers == nil {
		s.Servers = map[string]Server{}
	}
	return s, nil
}

// Change changes what is kept for one server, and writes the file. It reads the file again first:
// a second call may have changed something else in the meantime, and that stays.
func (s *Settings) Change(server string, change func(*Server)) error {
	now, err := Load(s.path)
	if err != nil {
		return err
	}
	s.Servers = now.Servers
	to := s.Servers[server]
	if change(&to); to == (Server{}) {
		delete(s.Servers, server)
	} else {
		s.Servers[server] = to
	}
	text, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return write(s.path, append(text, '\n'))
}

// write puts a whole new file in the place of the old one, so that a full disk or a second call at
// the same moment never leaves half a file. os.CreateTemp makes a file only its owner can read.
func write(path string, text []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".settings-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }() // it is gone when all went well
	_, err = f.Write(text)
	if closed := f.Close(); err == nil {
		err = closed
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
