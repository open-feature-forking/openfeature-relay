package flagdwasm

import (
	"errors"
	"fmt"
	"io/fs"
	"os"

	"github.com/tetratelabs/wazero"
)

// CompilationCacheDirKey is the evaluator setting that names a directory for the compiled flagd-evaluator module.
// Without it the module is compiled at every start, in memory. With it the first start compiles and writes the
// machine code to the directory, and later starts load it from there. The runtime executes the machine code it finds
// in the directory, so only the service user may be able to write to it.
const CompilationCacheDirKey = "compilationCacheDir"

// options reads the evaluator's settings. No setting is no option: the module is compiled in memory.
func options(config map[string]any) (dir string, err error) {
	for key := range config {
		if key != CompilationCacheDirKey {
			return "", fmt.Errorf("the flagd-wasm evaluator has no setting %q; its settings are: %s", key, CompilationCacheDirKey)
		}
	}
	raw, ok := config[CompilationCacheDirKey]
	if !ok {
		return "", nil
	}
	dir, isString := raw.(string)
	if !isString || dir == "" {
		return "", fmt.Errorf("the flagd-wasm evaluator's %s must name a directory, observed %v", CompilationCacheDirKey, raw)
	}
	return dir, nil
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
	if !info.IsDir() {
		return errors.New("is not a directory (a symbolic link is refused too)")
	}
	if err := checkOwner(info); err != nil {
		return err
	}
	if perm := info.Mode().Perm(); perm&0o022 != 0 {
		return fmt.Errorf("is writable by its group or by others (mode %04o); the runtime executes the machine code it "+
			"finds there, so make it writable only by the service user, for example with chmod 700", perm)
	}
	return nil
}

// checkEntry is a stub until the contents are checked.
func checkEntry(string, fs.FileInfo) error { return nil }
