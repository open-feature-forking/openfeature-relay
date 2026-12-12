package control

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// The combined flag document is the launchpad's allFlags.json: every flag file of the raw flags directory except the
// selector files, deep-merged into one map and encoded with two-space indentation. The merge and the encoder are the
// launchpad's, so the bytes are the ones the launchpad would have written. The map is decoded into interface{}, so a
// number is a float64 and is encoded the way a float64 is (10.0 becomes 10).

// combine reads the flag files of the directory and merges them, in the order of their names.
func combine(dir string) (map[string]any, error) {
	files, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("failed to read input directory: %v", err)
	}

	combined := make(map[string]any)
	for _, file := range files {
		if filepath.Ext(file.Name()) != ".json" || strings.HasPrefix(file.Name(), "selector-") {
			continue
		}
		content, err := os.ReadFile(filepath.Join(dir, file.Name()))
		if err != nil {
			return nil, fmt.Errorf("failed to read file %s: %v", file.Name(), err)
		}
		var data map[string]any
		if err := json.Unmarshal(content, &data); err != nil {
			return nil, fmt.Errorf("failed to parse JSON file %s: %v", file.Name(), err)
		}
		combined = deepMerge(combined, data)
	}
	return combined, nil
}

func deepMerge(dst, src map[string]any) map[string]any {
	for key, srcValue := range src {
		if dstValue, exists := dst[key]; exists {
			if srcMap, ok := srcValue.(map[string]any); ok {
				if dstMap, ok := dstValue.(map[string]any); ok {
					dst[key] = deepMerge(dstMap, srcMap)
					continue
				}
			}
		}
		dst[key] = srcValue
	}
	return dst
}

// encode returns the document bytes of the combined flags and their version, the digest of the bytes.
func encode(combined map[string]any) (document []byte, version string, err error) {
	document, err = json.MarshalIndent(combined, "", "  ")
	if err != nil {
		return nil, "", fmt.Errorf("failed to serialize combined JSON: %v", err)
	}
	sum := sha256.Sum256(document)
	return document, hex.EncodeToString(sum[:]), nil
}

// toggle switches the default variant of the flag between the two variants, as the launchpad does: when it is the
// first one it becomes the second, anything else becomes the first. It returns the new default variant.
func toggle(combined map[string]any, flag string, variants [2]string) (string, error) {
	flags, _ := combined["flags"].(map[string]any)
	entry, exists := flags[flag].(map[string]any)
	if !exists {
		return "", errors.New(flag + " not found in configuration")
	}
	next := variants[0]
	if entry["defaultVariant"] == variants[0] {
		next = variants[1]
	}
	entry["defaultVariant"] = next
	return next, nil
}

// The selector files are the flag files of the raw flags directory whose name starts with "selector-". They are not
// combined: the launchpad copies each as it is next to the combined flag document, and a configuration names it as a
// source of its own.

// metadataChangeFile is the selector file /change toggles besides the changing flag, as the launchpad does.
const metadataChangeFile = "selector-metadata-change-flags.json"

// selectorFile is a selector file the server holds: its bytes and their digest.
type selectorFile struct {
	data    []byte
	version string
}

// readSelectors reads the selector files of the directory, by name, with their bytes as they are.
func readSelectors(dir string) (map[string]selectorFile, error) {
	files, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("failed to read input directory: %v", err)
	}
	selectors := map[string]selectorFile{}
	for _, file := range files {
		if filepath.Ext(file.Name()) != ".json" || !strings.HasPrefix(file.Name(), "selector-") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, file.Name()))
		if err != nil {
			return nil, fmt.Errorf("failed to read file %s: %v", file.Name(), err)
		}
		sum := sha256.Sum256(data)
		selectors[file.Name()] = selectorFile{data: data, version: hex.EncodeToString(sum[:])}
	}
	return selectors, nil
}

// toggleMetadataChange flips the flag set metadata "version" of the metadata change file between "1" and "2", and with
// it the default variant ("foo", "bar") and the metadata "version" ("10", "11") of metadata-change-modified-flag, as
// the launchpad does. The other flags of the file are left as they are.
func toggleMetadataChange(data []byte) ([]byte, string, error) {
	var config map[string]any
	if err := json.Unmarshal(data, &config); err != nil {
		return nil, "", fmt.Errorf("failed to parse JSON file %s: %v", metadataChangeFile, err)
	}
	setMetadata, ok := config["metadata"].(map[string]any)
	if !ok {
		return nil, "", errors.New("flag set metadata not found in configuration")
	}
	flags, ok := config["flags"].(map[string]any)
	if !ok {
		return nil, "", errors.New("flags not found in configuration")
	}
	modified, ok := flags["metadata-change-modified-flag"].(map[string]any)
	if !ok {
		return nil, "", errors.New("metadata-change-modified-flag not found in configuration")
	}
	modifiedMetadata, ok := modified["metadata"].(map[string]any)
	if !ok {
		return nil, "", errors.New("metadata-change-modified-flag metadata not found in configuration")
	}
	if setMetadata["version"] == "1" {
		setMetadata["version"], modified["defaultVariant"], modifiedMetadata["version"] = "2", "bar", "11"
	} else {
		setMetadata["version"], modified["defaultVariant"], modifiedMetadata["version"] = "1", "foo", "10"
	}
	return encode(config)
}
