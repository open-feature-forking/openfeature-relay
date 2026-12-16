package flagdwasm

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	fe "github.com/open-feature/flagd-evaluator/go"
	"github.com/tetratelabs/wazero"
)

// CompilationCacheDirKey is the evaluator setting that names a directory for the compiled flagd-evaluator module.
// Without it the module is compiled at every start, in memory. With it the first start compiles and writes the
// machine code to the directory, and later starts load it from there. The runtime executes the machine code it finds
// in the directory, so only the service user may be able to write to it.
const CompilationCacheDirKey = "compilationCacheDir"

// ValidationModeKey is the evaluator setting that selects flagd-evaluator's validation mode: ValidationStrict,
// ValidationPermissive (the default) or ValidationOff. flagd's configuration format validates every flag before the
// evaluator sees it, whatever the mode.
const ValidationModeKey = "validationMode"

// The values of ValidationModeKey.
const (
	// ValidationStrict checks each flag against the flagd flag schema again when flagd-evaluator prepares it; a flag
	// the schema rejects resolves to PARSE_ERROR. flagd-evaluator compiles its validator module at start-up.
	ValidationStrict = "strict"
	// ValidationPermissive prepares every flag the configuration format accepted, without the schema.
	ValidationPermissive = "permissive"
	// ValidationOff is ValidationPermissive for prepared flags: flagd-evaluator never loads its validator module.
	ValidationOff = "off"
)

var validationModes = map[string]fe.ValidationMode{
	ValidationStrict:     fe.ValidationStrict,
	ValidationPermissive: fe.ValidationPermissive,
	ValidationOff:        fe.ValidationOff,
}

// settings are the evaluator's settings.
type settings struct {
	cacheDir string            // the directory of the compilation cache; empty: the module is compiled in memory
	mode     fe.ValidationMode // flagd-evaluator's validation mode
}

// defaultSettings are the settings of an evaluator configured with none.
var defaultSettings = settings{mode: fe.ValidationPermissive}

// options reads the evaluator's settings. A setting left out keeps its default.
func options(config map[string]any) (settings, error) {
	s := defaultSettings
	for key := range config {
		if key != CompilationCacheDirKey && key != ValidationModeKey {
			return s, fmt.Errorf("the flagd-wasm evaluator has no setting %q; its settings are: %s, %s",
				key, CompilationCacheDirKey, ValidationModeKey)
		}
	}
	if raw, ok := config[CompilationCacheDirKey]; ok {
		dir, isString := raw.(string)
		if !isString || dir == "" {
			return s, fmt.Errorf("the flagd-wasm evaluator's %s must name a directory, observed %v", CompilationCacheDirKey, raw)
		}
		s.cacheDir = dir
	}
	if raw, ok := config[ValidationModeKey]; ok {
		name, _ := raw.(string)
		mode, known := validationModes[name]
		if !known {
			return s, fmt.Errorf("the flagd-wasm evaluator's %s must be one of %s, %s or %s, observed %v",
				ValidationModeKey, ValidationStrict, ValidationPermissive, ValidationOff, raw)
		}
		s.mode = mode
	}
	return s, nil
}

// openCompilationCache opens the compilation cache in dir, creating the directory with mode 0700 when it does not
// exist. A directory that another user could write to is refused: the runtime executes the machine code it finds
// there.
func openCompilationCache(dir string) (wazero.CompilationCache, error) {
	if err := checkCacheDir(dir); err != nil {
		return nil, fmt.Errorf("the flagd-wasm evaluator's %s %q: %w", CompilationCacheDirKey, dir, err)
	}
	cache, err := wazero.NewCompilationCacheWithDir(dir)
	if err != nil {
		return nil, fmt.Errorf("the flagd-wasm evaluator's %s %q: %w", CompilationCacheDirKey, dir, err)
	}
	return cache, nil
}

// checkCacheDir checks the directory and everything already in it: wazero's version subdirectory and the cache files
// it loads. Each must be what the process user alone can change: not a symbolic link, owned by that user and without
// a group or other write bit. Read and search bits are not refused, so a 0750 directory is accepted, because nothing
// in it may be writable by the group either.
func checkCacheDir(dir string) error {
	info, err := os.Lstat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return fmt.Errorf("cannot create it: %w", err)
		}
		info, err = os.Lstat(dir)
	}
	if err != nil {
		return err
	}
	if info.Mode()&fs.ModeSymlink == 0 && !info.IsDir() {
		return errors.New("is not a directory")
	}
	if err := checkEntry(dir, info); err != nil {
		return err
	}
	return filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == dir {
			return nil
		}
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		return checkEntry(path, info)
	})
}

// checkEntry refuses an entry of the cache directory that someone other than the process user could change.
func checkEntry(path string, info fs.FileInfo) error {
	if info.Mode()&fs.ModeSymlink != 0 {
		return fmt.Errorf("%s is a symbolic link; the cache directory and its contents must not be links", path)
	}
	if err := checkOwner(info); err != nil {
		return fmt.Errorf("%s %w", path, err)
	}
	if perm := info.Mode().Perm(); perm&0o022 != 0 {
		return fmt.Errorf("%s is writable by its group or by others (mode %04o); the runtime executes the machine "+
			"code it finds there, so make it writable only by the service user, for example with chmod -R go-w", path, perm)
	}
	return nil
}
