package config

// Per-process auth token store (issue #139).
//
// Each daemon owns exactly one token file:
//
//	<os.UserConfigDir()>/myworktree/auth/<daemonID>.json
//
// The file holds only auth_token with mode 0600 inside an 0700 auth/
// directory. Loading at runtime is read-only: a missing, unreadable,
// over-permissive or malformed file is an error and is never created or
// repaired here. Only startup initialization and an explicit config write
// (Save) may create the directory and file, and they tighten an existing
// over-permissive auth/ directory instead of trusting MkdirAll's mode.
//
// No error below echoes the daemon ID, the token, the account name or the
// resolved local path: callers may log these errors directly.

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const (
	processAuthConfigDirName = "myworktree"
	processAuthDirName       = "auth"
	processAuthFileExt       = ".json"
	processAuthDirPerm       = 0o700
	processAuthFilePerm      = 0o600
	processAuthTmpPrefix     = "."
	processAuthTmpSuffix     = ".tmp"
	processAuthTmpAttempts   = 8
)

// Sentinel errors. Every one carries static text only.
var (
	ErrProcessAuthDaemonID    = errors.New("config: invalid daemon id")
	ErrProcessAuthConfigDir   = errors.New("config: user config directory unavailable")
	ErrProcessAuthDirMissing  = errors.New("config: process auth directory missing")
	ErrProcessAuthDirInvalid  = errors.New("config: process auth path is not a real directory")
	ErrProcessAuthDirPerms    = errors.New("config: process auth directory permissions too permissive")
	ErrProcessAuthFileMissing = errors.New("config: process auth file missing")
	ErrProcessAuthFileType    = errors.New("config: process auth file is not a regular file")
	ErrProcessAuthFilePerms   = errors.New("config: process auth file permissions too permissive")
	ErrProcessAuthParse       = errors.New("config: process auth file is not valid JSON")
	ErrProcessAuthIO          = errors.New("config: process auth file operation failed")
)

// daemonIDPattern matches the mint format exactly: 64 lowercase hex chars.
// \A / \z keep trailing newlines and any other padding out of the match.
var daemonIDPattern = regexp.MustCompile(`\A[0-9a-f]{64}\z`)

// processAuthDoc is the on-disk shape of a per-process token file.
type processAuthDoc struct {
	AuthToken string `json:"auth_token"`
}

// processAuthConfigDir resolves the base config directory. Production always
// uses os.UserConfigDir(); the only redirect is the explicit test seam below.
var processAuthConfigDir = defaultProcessAuthConfigDir

// processAuthChmod / processAuthRename are indirected only so tests can drive
// the tightening-failure and rename-failure cleanup paths. They are never set
// by production code.
var (
	processAuthChmod  = os.Chmod
	processAuthRename = os.Rename
)

// SetProcessAuthConfigDirForTest redirects the base config directory for tests
// and returns the restore function. It must never be called from production
// code paths.
func SetProcessAuthConfigDirForTest(dirFunc func() (string, error)) func() {
	old := processAuthConfigDir
	processAuthConfigDir = dirFunc
	return func() { processAuthConfigDir = old }
}

func defaultProcessAuthConfigDir() (string, error) {
	return os.UserConfigDir()
}

// ValidateDaemonID accepts only the minted daemon ID format: 64 lowercase hex
// characters. Empty strings, ".", "..", separators, over-long input, uppercase,
// whitespace and non-hex are all rejected.
func ValidateDaemonID(id string) error {
	if !daemonIDPattern.MatchString(id) {
		return ErrProcessAuthDaemonID
	}
	return nil
}

func processAuthDir() (string, error) {
	base, err := processAuthConfigDir()
	if err != nil {
		// Not wrapped: the underlying message can quote an environment value
		// that contains the account name.
		return "", ErrProcessAuthConfigDir
	}
	return filepath.Join(base, processAuthConfigDirName, processAuthDirName), nil
}

// ProcessAuthPath returns the token file path for a validated daemon ID.
func ProcessAuthPath(daemonID string) (string, error) {
	if err := ValidateDaemonID(daemonID); err != nil {
		return "", err
	}
	dir, err := processAuthDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, daemonID+processAuthFileExt), nil
}

// inspectProcessAuthDir validates an existing auth/ directory without touching
// it: real directory (no symlink), no group/other permission bits.
func inspectProcessAuthDir(dir string) error {
	info, err := os.Lstat(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ErrProcessAuthDirMissing
		}
		return ErrProcessAuthIO
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return ErrProcessAuthDirInvalid
	}
	if info.Mode().Perm()&0o077 != 0 {
		return ErrProcessAuthDirPerms
	}
	return nil
}

// prepareProcessAuthDir is the startup/explicit-write counterpart: it creates a
// missing auth/ directory and actively tightens a pre-existing
// over-permissive one, refusing if the mode cannot be brought back to 0700.
func prepareProcessAuthDir(dir string) error {
	info, err := os.Lstat(dir)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return ErrProcessAuthIO
		}
		if err := os.MkdirAll(dir, processAuthDirPerm); err != nil {
			return ErrProcessAuthIO
		}
		info, err = os.Lstat(dir)
		if err != nil {
			return ErrProcessAuthIO
		}
		// MkdirAll applies the process umask, so re-assert the exact mode.
		if info.Mode().Perm() != processAuthDirPerm {
			if err := processAuthChmod(dir, processAuthDirPerm); err != nil {
				return ErrProcessAuthIO
			}
			info, err = os.Lstat(dir)
			if err != nil {
				return ErrProcessAuthIO
			}
			if info.Mode().Perm() != processAuthDirPerm {
				return ErrProcessAuthDirPerms
			}
		}
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return ErrProcessAuthDirInvalid
	}
	if info.Mode().Perm()&0o077 != 0 {
		if err := processAuthChmod(dir, processAuthDirPerm); err != nil {
			return ErrProcessAuthIO
		}
		info, err = os.Lstat(dir)
		if err != nil {
			return ErrProcessAuthIO
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return ErrProcessAuthDirInvalid
		}
		if info.Mode().Perm()&0o077 != 0 {
			return ErrProcessAuthDirPerms
		}
	}
	return nil
}

// LoadProcessAuth reads this process's token. It is read-only: nothing is
// created, chmod'ed or repaired here, and a missing or damaged file is an
// error (unlike the legacy global config's "missing = empty config").
// A legitimate empty token returns ("", nil); a non-empty token is returned
// verbatim.
func LoadProcessAuth(daemonID string) (string, error) {
	path, err := ProcessAuthPath(daemonID)
	if err != nil {
		return "", err
	}
	if err := inspectProcessAuthDir(filepath.Dir(path)); err != nil {
		return "", err
	}
	info, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", ErrProcessAuthFileMissing
		}
		return "", ErrProcessAuthIO
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return "", ErrProcessAuthFileType
	}
	if info.Mode() != processAuthFilePerm {
		return "", ErrProcessAuthFilePerms
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", ErrProcessAuthFileMissing
		}
		return "", ErrProcessAuthIO
	}
	// Decoded strictly: the file must be a JSON object carrying auth_token as a
	// JSON string. An empty file, null, an array, a bare string, a missing key
	// or a non-string value all count as damaged, which keeps a cleared file
	// ({"auth_token":""}) distinguishable from a broken one. Extra keys are
	// ignored so a future field cannot make a running daemon fail closed.
	var doc struct {
		AuthToken json.RawMessage `json:"auth_token"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return "", ErrProcessAuthParse
	}
	if !isJSONString(doc.AuthToken) {
		return "", ErrProcessAuthParse
	}
	var token string
	if err := json.Unmarshal(doc.AuthToken, &token); err != nil {
		return "", ErrProcessAuthParse
	}
	return token, nil
}

func isJSONString(raw json.RawMessage) bool {
	s := strings.TrimSpace(string(raw))
	return len(s) > 0 && s[0] == '"'
}

// SaveProcessAuth writes this process's token file atomically. It is shared by
// startup initialization and an explicit config write. An empty token still
// writes a valid JSON file: clearing never deletes the file.
func SaveProcessAuth(daemonID, token string) error {
	path, err := ProcessAuthPath(daemonID)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := prepareProcessAuthDir(dir); err != nil {
		return err
	}
	if info, err := os.Lstat(path); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return ErrProcessAuthFileType
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return ErrProcessAuthIO
	}

	data, err := json.Marshal(processAuthDoc{AuthToken: token})
	if err != nil {
		return ErrProcessAuthIO
	}

	tmp, err := createProcessAuthTemp(dir, daemonID)
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	renamed := false
	defer func() {
		if !renamed {
			_ = os.Remove(tmpName)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return ErrProcessAuthIO
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return ErrProcessAuthIO
	}
	if err := tmp.Chmod(processAuthFilePerm); err != nil {
		_ = tmp.Close()
		return ErrProcessAuthIO
	}
	if err := tmp.Close(); err != nil {
		return ErrProcessAuthIO
	}
	if err := processAuthRename(tmpName, path); err != nil {
		return ErrProcessAuthIO
	}
	renamed = true

	info, err := os.Lstat(path)
	if err != nil {
		return ErrProcessAuthIO
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return ErrProcessAuthFileType
	}
	if info.Mode() != processAuthFilePerm {
		return ErrProcessAuthFilePerms
	}
	return nil
}

// createProcessAuthTemp opens a unique temporary file in the token directory
// with O_CREATE|O_EXCL and mode 0600. The name can never collide with a
// <daemonID>.json token file.
func createProcessAuthTemp(dir, daemonID string) (*os.File, error) {
	for attempt := 0; attempt < processAuthTmpAttempts; attempt++ {
		name := filepath.Join(dir, processAuthTempName(daemonID))
		f, err := os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, processAuthFilePerm)
		if err == nil {
			return f, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return nil, ErrProcessAuthIO
		}
	}
	return nil, ErrProcessAuthIO
}

func processAuthTempName(daemonID string) string {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		// crypto/rand does not fail in practice; a constant suffix still keeps
		// the name non-colliding with any token file, and O_EXCL arbitrates.
		return processAuthTmpPrefix + daemonID + processAuthTmpSuffix
	}
	return processAuthTmpPrefix + daemonID + "." + hex.EncodeToString(buf[:]) + processAuthTmpSuffix
}

// DeleteProcessAuth removes only this daemon's own <daemonID>.json, at the end
// of its own lifetime. It never removes the auth/ directory and never cleans
// up another daemon's file. A missing directory or file is reported as success
// (idempotent shutdown cleanup); a symlinked or non-regular target is refused.
func DeleteProcessAuth(daemonID string) error {
	path, err := ProcessAuthPath(daemonID)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	dirInfo, err := os.Lstat(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return ErrProcessAuthIO
	}
	if dirInfo.Mode()&os.ModeSymlink != 0 || !dirInfo.IsDir() {
		return ErrProcessAuthDirInvalid
	}
	info, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return ErrProcessAuthIO
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return ErrProcessAuthFileType
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return ErrProcessAuthIO
	}
	return nil
}
