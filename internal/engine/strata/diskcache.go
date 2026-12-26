package strata

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// Strata's conversation cache has a second tier on disk, on by default in
// 0.2.23 to 0.2.44 at least: up to 32 GiB beside the model's pack, written whole each
// time a conversation leaves RAM (4.2 GB at 237k tokens). That wears an
// ordinary SSD without anybody having asked for it, so on a viiwork node the
// tier is off unless the JSON names it (owner, 2026-12-26).
const (
	diskCacheFlags = "--conversation-spill-" // -dir, -mib, -persist, -idle-s
	diskCacheOff   = "--conversation-spill-mib"
)

// configFor is the JSON a backend is started with: models[].path itself, or a
// copy of it with the disk tier turned off. The server takes no such flag of
// its own, only the file's "args", and the operator's file is never written.
//
// The file is used as it is when it carries any of the tier's flags, and when
// the engine program does not know them: Strata's other engines and older
// builds exit on, or complain about, an argument they do not know.
//
// Failing to write the copy costs the default, not the backend: the original
// starts, and the log says so.
func (e *Engine) configFor(path string, port int) string {
	raw, err := readConfigFile(path)
	if err != nil {
		return path // readConfig has just read it; the server will say
	}
	copied, err := withoutDiskCache(raw)
	if err != nil || copied == nil {
		return path
	}
	name, err := e.writeCopy(port, copied)
	if err != nil {
		log.Printf("strata: %s: cannot turn Strata's disk cache off (%v): it may write up to 32 GiB beside the model; add %q, \"0\" to \"args\"", path, err, diskCacheOff)
		return path
	}
	log.Printf("strata: %s: Strata's disk cache is off (default); to use it, set --conversation-spill-dir in \"args\"", path)
	return name
}

// withoutDiskCache is raw with the tier turned off in "args", or nil when the
// file is to be used as it is.
func withoutDiskCache(raw []byte) ([]byte, error) {
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(raw, &keys); err != nil {
		return nil, err
	}
	args, err := stringList(keys["args"])
	if err != nil {
		return nil, err
	}
	// "user_args" are the operator's own, kept apart by upstream's app and
	// merged over "args" by the server.
	user, err := stringList(keys["user_args"])
	if err != nil {
		return nil, err
	}
	asked := func(a string) bool { return strings.HasPrefix(a, diskCacheFlags) }
	if slices.ContainsFunc(args, asked) || slices.ContainsFunc(user, asked) {
		return nil, nil
	}
	if !knowsFlag(programPath(keys), diskCacheOff) {
		return nil, nil
	}
	if keys["args"], err = json.Marshal(append(args, diskCacheOff, "0")); err != nil {
		return nil, err
	}
	return json.Marshal(keys)
}

func stringList(raw json.RawMessage) ([]string, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var list []string
	err := json.Unmarshal(raw, &list)
	return list, err
}

// programPath is "exe" as an absolute path, "" when the file does not say.
func programPath(keys map[string]json.RawMessage) string {
	var exe, cwd string
	if json.Unmarshal(keys["exe"], &exe) != nil || exe == "" {
		return ""
	}
	if filepath.IsAbs(exe) {
		return exe
	}
	if json.Unmarshal(keys["cwd"], &cwd) != nil || !filepath.IsAbs(cwd) {
		return ""
	}
	return filepath.Join(cwd, exe)
}

// knowsFlag reports whether the program at path contains flag as text, which
// is how upstream's own server decides what an engine build accepts
// (engine_has_text). The program is some 250 MB, so it is read in pieces.
func knowsFlag(path, flag string) bool {
	if path == "" {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	return contains(f, []byte(flag))
}

func contains(r io.Reader, want []byte) bool {
	const size = 1 << 20
	br := bufio.NewReaderSize(r, size)
	for {
		block, err := br.Peek(size)
		if bytes.Contains(block, want) {
			return true
		}
		if err != nil { // the last, short block (or a read error)
			return false
		}
		// Keep a flag's length less one, for one that spans two blocks.
		if _, err := br.Discard(size - len(want) + 1); err != nil {
			return false
		}
	}
}

// writeCopy writes a backend's copy to a directory only this user can enter:
// the JSON names the program the server runs. It is written again at every
// launch, so an edit to models[].path is picked up as before.
func (e *Engine) writeCopy(port int, raw []byte) (string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.copies != "" {
		if _, err := os.Stat(e.copies); errors.Is(err, os.ErrNotExist) {
			e.copies = "" // a cleaner of the temporary directory
		}
	}
	if e.copies == "" {
		dir, err := os.MkdirTemp("", "viiwork-strata-")
		if err != nil {
			return "", err
		}
		e.copies = dir
	}
	name := filepath.Join(e.copies, "backend-"+strconv.Itoa(port)+".json")
	if err := os.WriteFile(name, raw, 0o600); err != nil {
		return "", fmt.Errorf("write %s: %w", name, err)
	}
	return name, nil
}
