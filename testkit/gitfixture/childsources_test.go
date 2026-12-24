// size: medium: asks the go command which files it reads, the one authority on it; it writes nothing.
package gitfixture

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"
	"testing/fstest"
)

const moduleRoot = "../.."

// listedFiles prints one "<dir>\t<file>" line per file of the main module that
// `go list` names: Go files, test files and embedded files.
const listedFiles = `{{if .Module}}{{if .Module.Main}}{{$dir := .Dir}}` +
	`{{range .GoFiles}}{{$dir}}{{"\t"}}{{.}}{{"\n"}}{{end}}` +
	`{{range .EmbedFiles}}{{$dir}}{{"\t"}}{{.}}{{"\n"}}{{end}}` +
	`{{range .TestGoFiles}}{{$dir}}{{"\t"}}{{.}}{{"\n"}}{{end}}` +
	`{{range .XTestGoFiles}}{{$dir}}{{"\t"}}{{.}}{{"\n"}}{{end}}` +
	`{{range .TestEmbedFiles}}{{$dir}}{{"\t"}}{{.}}{{"\n"}}{{end}}` +
	`{{range .XTestEmbedFiles}}{{$dir}}{{"\t"}}{{.}}{{"\n"}}{{end}}` +
	`{{end}}{{end}}`

// TestSourcesCoverWhatGoReads compares the walk with the go command's own
// answer: a package or an embedded file outside sourceRoots fails here, before
// it can hide behind a cached result.
func TestSourcesCoverWhatGoReads(t *testing.T) {
	t.Parallel()

	if err := DeclareSources(moduleRoot); err != nil {
		t.Fatal(err)
	}
	opened, err := openSources(os.DirFS(moduleRoot))
	if err != nil {
		t.Fatal(err)
	}
	covered := make(map[string]bool, len(opened))
	for _, name := range opened {
		covered[name] = true
	}

	root, err := filepath.Abs(moduleRoot)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("go", "list", "-deps", "-test", "-f", listedFiles, "./cmd/...", "./internal/...", "./testkit/...")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "GOWORK=off")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list: %v", err)
	}
	checked := 0
	for _, line := range strings.Split(string(out), "\n") {
		dir, file, found := strings.Cut(line, "\t")
		if !found || filepath.IsAbs(file) { // an absolute name is a generated test main in the build cache
			continue
		}
		rel, err := filepath.Rel(root, filepath.Join(dir, file))
		if err != nil {
			t.Fatal(err)
		}
		checked++
		if !covered[filepath.ToSlash(rel)] {
			t.Errorf("the go command reads %s and DeclareSources does not open it: add its top directory to sourceRoots", rel)
		}
	}
	if checked == 0 {
		t.Fatal("go list named no file of this module, so nothing was compared")
	}
}

// TestGoFilesMissesNone walks the whole module, which GoFiles does not, so a
// Go file in a new directory cannot fall out of the scans that use it. It
// lists the module root, so a commit makes this one package run again.
func TestGoFilesMissesNone(t *testing.T) {
	t.Parallel()

	got, err := GoFiles(moduleRoot)
	if err != nil {
		t.Fatal(err)
	}
	all, err := goFiles(os.DirFS(moduleRoot), []string{"."})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range all {
		if !slices.Contains(got, name) {
			t.Errorf("GoFiles misses %s: add its directory to goRoots", name)
		}
	}
	if len(got) != len(all) {
		t.Errorf("GoFiles names %d files, the whole module holds %d", len(got), len(all))
	}
}

// goChild matches an argv that starts a go command reading this module.
var goChild = regexp.MustCompile(`"go",\s*"(?:build|install|list|run|test|vet)"`)

// TestEveryGoChildDeclaresItsSources is the class behind DeclareSources: a test
// package that starts the go command calls DeclareSources, or its result can be
// answered from the cache after the child's sources changed.
func TestEveryGoChildDeclaresItsSources(t *testing.T) {
	t.Parallel()

	module := os.DirFS(moduleRoot)
	opened, err := openSources(module)
	if err != nil {
		t.Fatal(err)
	}
	missing, spawning, err := undeclared(module, opened)
	if err != nil {
		t.Fatal(err)
	}
	if spawning == 0 {
		t.Fatal("found no test package that starts the go command: the pattern matches nothing")
	}
	for _, dir := range missing {
		t.Errorf("%s: a test starts the go command and nothing in the package calls gitfixture.DeclareSources", dir)
	}
}

// TestUndeclaredNamesTheSilentPackage is the scan's own refusal.
func TestUndeclaredNamesTheSilentPackage(t *testing.T) {
	t.Parallel()

	const spawn = `exec.Command("go", "build", "./cmd/a2a")`
	module := fstest.MapFS{
		"internal/silent/a_test.go":   {Data: []byte(spawn)},
		"internal/declared/a_test.go": {Data: []byte(spawn)},
		"internal/declared/b_test.go": {Data: []byte(`gitfixture.DeclareSources(root)`)},
		"internal/quiet/a_test.go":    {Data: []byte(`exec.Command("git", "status")`)},
	}
	names := []string{"internal/silent/a_test.go", "internal/declared/a_test.go", "internal/declared/b_test.go", "internal/quiet/a_test.go"}
	missing, spawning, err := undeclared(module, names)
	if err != nil {
		t.Fatal(err)
	}
	if spawning != 2 || len(missing) != 1 || missing[0] != "internal/silent" {
		t.Fatalf("undeclared = %v of %d spawning packages, want [internal/silent] of 2", missing, spawning)
	}
}

// TestOpenSourcesRefusesAMissingRoot: a renamed source root is an error, never a
// smaller set of inputs.
func TestOpenSourcesRefusesAMissingRoot(t *testing.T) {
	t.Parallel()

	module := fstest.MapFS{"go.mod": {}, "go.sum": {}, "cmd/a2a/main.go": {}}
	if _, err := openSources(module); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("openSources without internal/ = %v, want fs.ErrNotExist", err)
	}
}

// unreadableFS refuses to list one directory.
type unreadableFS struct {
	fstest.MapFS
	dir string
}

func (f unreadableFS) ReadDir(name string) ([]fs.DirEntry, error) {
	if name == f.dir {
		return nil, &fs.PathError{Op: "readdir", Path: name, Err: fs.ErrPermission}
	}
	entries, err := f.MapFS.ReadDir(name)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", name, err)
	}
	return entries, nil
}

// TestGoFilesToleratesOnlyAnAbsentPrivateRoot: the public copy of the
// repository has no docs/runbooks, so that root alone may be absent. Every
// other failure to walk a root is an error.
func TestGoFilesToleratesOnlyAnAbsentPrivateRoot(t *testing.T) {
	t.Parallel()

	const private = "docs/runbooks"
	for _, tc := range []struct {
		name, absent, unreadable string
		want                     error
	}{
		{name: "private root present and walked"},
		{name: "private root absent", absent: private},
		{name: "private root unreadable", unreadable: private, want: fs.ErrPermission},
		{name: "cmd absent", absent: "cmd", want: fs.ErrNotExist},
		{name: "internal absent", absent: "internal", want: fs.ErrNotExist},
		{name: "scripts absent", absent: "scripts", want: fs.ErrNotExist},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			module := fstest.MapFS{}
			var want []string
			for _, root := range goRoots {
				if root == tc.absent {
					continue
				}
				module[root+"/a.go"] = &fstest.MapFile{}
				want = append(want, root+"/a.go")
			}
			got, err := goFiles(unreadableFS{MapFS: module, dir: tc.unreadable}, goRoots)
			if !errors.Is(err, tc.want) {
				t.Fatalf("goFiles error = %v, want %v", err, tc.want)
			}
			if tc.want == nil && !slices.Equal(got, want) {
				t.Errorf("goFiles = %v, want %v", got, want)
			}
		})
	}
}

// undeclared returns the package directories of names whose test files start
// the go command and never call DeclareSources, and how many start it at all.
func undeclared(module fs.FS, names []string) (missing []string, spawning int, err error) {
	spawns, declares := map[string]bool{}, map[string]bool{}
	for _, name := range names {
		if !strings.HasSuffix(name, "_test.go") {
			continue
		}
		raw, err := fs.ReadFile(module, name)
		if err != nil {
			return nil, 0, fmt.Errorf("read %s: %w", name, err)
		}
		dir := path.Dir(name)
		spawns[dir] = spawns[dir] || goChild.Match(raw)
		declares[dir] = declares[dir] || strings.Contains(string(raw), "gitfixture.DeclareSources(") || dir == "testkit/gitfixture"
	}
	for dir, spawn := range spawns {
		if !spawn {
			continue
		}
		spawning++
		if !declares[dir] {
			missing = append(missing, dir)
		}
	}
	sort.Strings(missing)
	return missing, spawning, nil
}
