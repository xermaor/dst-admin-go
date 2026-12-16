package luajit

import (
	"context"
	"debug/elf"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

var defaultLibraryDirs = []string{
	"/lib/x86_64-linux-gnu",
	"/usr/lib/x86_64-linux-gnu",
	"/lib64",
	"/usr/lib64",
	"/lib",
	"/usr/lib",
}

// findLibrary reports whether soname exists as a regular file inside one of
// dirs. It only inspects the filesystem and never loads library code.
func findLibrary(soname string, dirs []string) bool {
	if soname == "" || strings.ContainsAny(soname, "/\\\x00") || soname == "." || soname == ".." {
		return false
	}
	for _, dir := range dirs {
		if dir == "" {
			continue
		}
		info, err := os.Stat(filepath.Join(dir, soname))
		if err == nil && info.Mode().IsRegular() {
			return true
		}
	}
	return false
}

func ldconfigLibraries() map[string]string {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ldconfig", "-p").Output()
	if err != nil {
		return nil
	}
	libs := make(map[string]string)
	for _, line := range strings.Split(string(out), "\n") {
		idx := strings.Index(line, "=>")
		if idx < 0 {
			continue
		}
		left := strings.TrimSpace(line[:idx])
		right := strings.TrimSpace(line[idx+2:])
		fields := strings.Fields(left)
		if len(fields) == 0 || right == "" {
			continue
		}
		libs[fields[0]] = right
	}
	return libs
}

func ldconfigHas(libs map[string]string, soname string) bool {
	if len(libs) == 0 {
		return false
	}
	libPath, ok := libs[soname]
	if !ok {
		return false
	}
	info, err := os.Stat(libPath)
	return err == nil && info.Mode().IsRegular()
}

// expandELFRunpaths expands colon-separated ELF RUNPATH/RPATH entries relative
// to the ELF file's directory ($ORIGIN). Empty and malformed entries are ignored.
func expandELFRunpaths(entries []string, origin string) []string {
	var dirs []string
	for _, entry := range entries {
		for _, part := range strings.Split(entry, ":") {
			part = strings.TrimSpace(part)
			if part == "" || strings.ContainsRune(part, 0) {
				continue
			}
			part = strings.ReplaceAll(part, "${ORIGIN}", origin)
			part = strings.ReplaceAll(part, "$ORIGIN", origin)
			if !filepath.IsAbs(part) {
				part = filepath.Join(origin, part)
			}
			dirs = append(dirs, filepath.Clean(part))
		}
	}
	return dirs
}

// CheckDependencies statically inspects DT_NEEDED entries of the package's
// shared objects and verifies each dependency can be resolved on this host.
// Package-shipped libraries (package root and ELF RUNPATH/RPATH directories)
// count as resolved in addition to host libraries.
// Package code is never loaded or executed.
func CheckDependencies(extractedRoot string) (missing []string, err error) {
	return CheckDependenciesWithDirs(extractedRoot)
}

// CheckDependenciesWithDirs is CheckDependencies with extra host library
// directories (for example the DST installation's own lib64).
func CheckDependenciesWithDirs(extractedRoot string, extraDirs ...string) (missing []string, err error) {
	if runtime.GOOS != "linux" {
		return nil, fmt.Errorf("%w: LuaJIT2 packages require Linux x86-64", ErrUnsupported)
	}
	needed := make(map[string]struct{})
	packageDirs := []string{filepath.Clean(extractedRoot)}
	seenDirs := map[string]struct{}{packageDirs[0]: {}}
	addPkgDir := func(dir string) {
		if dir == "" {
			return
		}
		if _, ok := seenDirs[dir]; ok {
			return
		}
		seenDirs[dir] = struct{}{}
		packageDirs = append(packageDirs, dir)
	}
	for _, relPath := range elfFiles {
		filePath := filepath.Join(extractedRoot, filepath.FromSlash(relPath))
		f, err := elf.Open(filePath)
		if err != nil {
			return nil, fmt.Errorf("%w: open %s: %v", ErrInvalidPackage, relPath, err)
		}
		libs, libErr := f.ImportedLibraries()
		var runpathEntries []string
		for _, tag := range []elf.DynTag{elf.DT_RUNPATH, elf.DT_RPATH} {
			values, _ := f.DynString(tag)
			runpathEntries = append(runpathEntries, values...)
		}
		f.Close()
		if libErr != nil {
			return nil, fmt.Errorf("%w: read dependencies of %s: %v", ErrInvalidPackage, relPath, libErr)
		}
		for _, lib := range libs {
			if lib != "" {
				needed[lib] = struct{}{}
			}
		}
		for _, dir := range expandELFRunpaths(runpathEntries, filepath.Dir(filePath)) {
			addPkgDir(dir)
		}
	}

	dirs := make([]string, 0, len(packageDirs)+len(extraDirs)+len(defaultLibraryDirs))
	dirs = append(dirs, packageDirs...)
	for _, dir := range extraDirs {
		if dir != "" {
			dirs = append(dirs, filepath.Clean(dir))
		}
	}
	dirs = append(dirs, defaultLibraryDirs...)
	ldconfig := ldconfigLibraries()
	for lib := range needed {
		if findLibrary(lib, dirs) || ldconfigHas(ldconfig, lib) {
			continue
		}
		missing = append(missing, lib)
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		return missing, fmt.Errorf("%w: %s", ErrDependencyMissing, strings.Join(missing, ", "))
	}
	return nil, nil
}
