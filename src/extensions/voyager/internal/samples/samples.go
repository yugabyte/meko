// Package samples holds the sample source databases that ship with the factory, embedded in the
// binary. Each is a folder of SQL schema files (schema.sql, stats.json, export_stats.sql and a
// README), written to <factory home>/samples/<name>/ so a person can open it, copy it and submit
// it. The extension installs as one binary, so there is no other place for loose files.
package samples

import (
	"bytes"
	"embed"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
)

//go:embed subscriptions
var files embed.FS

// Default is the sample the Submit dialog offers.
const Default = "subscriptions"

// Names lists the samples, sorted.
func Names() []string {
	ents, _ := fs.ReadDir(files, ".")
	var out []string
	for _, e := range ents {
		if e.IsDir() {
			out = append(out, e.Name())
		}
	}
	sort.Strings(out)
	return out
}

// Has says whether name is a sample.
func Has(name string) bool {
	for _, n := range Names() {
		if n == name {
			return true
		}
	}
	return false
}

// Dir is the sample's folder under root (<factory home>/samples).
func Dir(root, name string) string { return filepath.Join(root, name) }

// File returns one of a sample's embedded files.
func File(name, file string) ([]byte, error) {
	return files.ReadFile(path.Join(name, file))
}

// Install writes every sample under root. A file that is missing, or whose contents differ from
// the binary's, is written again, so the folder always matches the installed version. Files a
// person added are left alone.
func Install(root string) error {
	for _, name := range Names() {
		if err := install(root, name); err != nil {
			return err
		}
	}
	return nil
}

// Ensure installs one sample and returns its folder.
func Ensure(root, name string) (string, error) {
	if !Has(name) {
		return "", fmt.Errorf("no sample named %q (there is %s)", name, joinNames())
	}
	return Dir(root, name), install(root, name)
}

func install(root, name string) error {
	dir := Dir(root, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	ents, err := fs.ReadDir(files, name)
	if err != nil {
		return err
	}
	for _, e := range ents {
		if e.IsDir() {
			continue
		}
		want, err := files.ReadFile(path.Join(name, e.Name()))
		if err != nil {
			return err
		}
		p := filepath.Join(dir, e.Name())
		if have, err := os.ReadFile(p); err == nil && bytes.Equal(have, want) {
			continue
		}
		if err := os.WriteFile(p, want, 0o644); err != nil {
			return fmt.Errorf("sample %s: %w", name, err)
		}
	}
	return nil
}

func joinNames() string {
	ns := Names()
	if len(ns) == 1 {
		return ns[0]
	}
	return fmt.Sprint(ns)
}
