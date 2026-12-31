// Command build compiles every Lambda that rdk generated into
// .rdk/build/<name>.zip, ready for Terraform to deploy, and the relay of each
// table that sends events (rdk-managed/table-relay). rdk copies it, byte
// for byte, to rdk-managed/build/ on every apply, so edits made there are
// lost; it is also a real package in rdk's own module so that it is compiled
// and unit tested there. Run it from the repository root:
//
//	go run ./rdk-managed/build
//
// A repository without a go.mod runs its files: go run rdk-managed/build/*.go
//
// It uses only the standard library: the generated tree must add no build
// dependency of its own, and being Go it needs no zip tool and runs anywhere.
//
// Unlike the rest of rdk it is a standalone program, so it talks to stdout and
// stderr itself rather than through rdk's logger.
package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// scratchGitignore is the content of .rdk/.gitignore. It must equal what
// rdk's repofs writes; a test in rdk asserts the two stay identical.
const scratchGitignore = "*\n"

// pin is a module the generated Lambda code imports, directly or not, and the
// lowest version of it the build accepts.
type pin struct{ Path, Version string }

// Runner runs the go tool in dir (the process's own directory if empty) with
// the given arguments (not including "go") and returns what it wrote to
// stdout. A failure's error carries go's stderr text, kept apart from stdout
// so that go's progress chatter ("go: finding module...") cannot end up inside
// a diff. env is the complete environment, or nil for the process's own.
type Runner interface {
	Run(dir string, env []string, args ...string) ([]byte, error)
}

// replaceInfo and listedModule are the parts of `go list -m -json` used here.
type replaceInfo struct{ Path, Version string }

type listedModule struct {
	Path, Version string
	Replace       *replaceInfo
	Error         *struct{ Err string }
}

// goRunner is the real Runner.
type goRunner struct{}

func (goRunner) Run(dir string, env []string, args ...string) ([]byte, error) {
	cmd := exec.Command("go", args...)
	cmd.Dir = dir
	cmd.Env = env
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		// go's own words are what the user needs; "exit status 1" is not.
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			err = errors.New(msg)
		}
	}
	return out, err
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr, goRunner{}))
}

// run is main with its dependencies passed in, so tests can drive it. It
// returns the process exit code and never panics: every failure becomes a
// message on stderr that names the Lambda it concerns.
func run(args []string, stdout, stderr io.Writer, r Runner) int {
	if len(args) > 0 {
		fmt.Fprintln(stderr, "usage: go run ./rdk-managed/build (takes no arguments; run it from anywhere in the module)")
		return 2
	}

	// Everything is relative to the module root, wherever this was started:
	// run from handlers/, a build that looked in ./rdk-managed would find
	// nothing, succeed, and let a pipeline deploy stale zips.
	root, err := moduleRoot(r)
	if err != nil {
		fmt.Fprintf(stderr, "build: %v\n", err)
		return 1
	}
	if fi, err := os.Stat(filepath.Join(root, "rdk-managed")); err != nil || !fi.IsDir() {
		fmt.Fprintf(stderr, "build: no rdk-managed/ at %s: run rdk apply first\n", root)
		return 1
	}

	// The Lambdas are whatever directories rdk apply left under
	// rdk-managed/lambda/, in sorted order. There is deliberately no
	// generated list of them: that keeps this program identical for every
	// repo, which is what lets rdk test it as ordinary code.
	names, err := lambdaNames(root)
	if err != nil {
		fmt.Fprintf(stderr, "build: finding the Lambdas: %v\n", err)
		return 1
	}
	tables, err := tableNames(root)
	if err != nil {
		fmt.Fprintf(stderr, "build: finding the tables that send events: %v\n", err)
		return 1
	}
	if len(tables) > 0 {
		if err := buildRelays(root, tables, r); err != nil {
			fmt.Fprintf(stderr, "build: the relay for tables' events: %v\n", err)
			return 1
		}
		for _, name := range tables {
			fmt.Fprintf(stdout, "built .rdk/build/%s.zip\n", name)
		}
	}
	if len(names) == 0 && len(tables) > 0 {
		return 0
	}
	if len(names) == 0 {
		// Nothing to do is not a failure: rdk-managed/ exists, it just has
		// no kind: lambda definitions, so scripts can run this
		// unconditionally.
		fmt.Fprintln(stdout, "build: no Lambdas found in rdk-managed/lambda/; nothing to build")
		return 0
	}

	notes, err := checkModule(root, r)
	for _, n := range notes {
		fmt.Fprintf(stdout, "build: note: %s\n", n)
	}
	if err != nil {
		fmt.Fprintf(stderr, "build: %v\n", err)
		return 1
	}

	for _, name := range names {
		if err := buildOne(root, name, r); err != nil {
			fmt.Fprintf(stderr, "build: lambda %s: %v\n", name, err)
			return 1
		}
		fmt.Fprintf(stdout, "built .rdk/build/%s.zip\n", name)
	}
	return 0
}

// moduleRoot finds the directory of the go.mod that governs the current
// directory. A repository whose only Go code is rdk's relay has none of its own,
// and then a go.mod in a folder above is another project's: so that is looked at first.
func moduleRoot(r Runner) (string, error) {
	if here, err := os.Getwd(); err == nil && isDir(filepath.Join(here, relayDir)) {
		if _, err := os.Stat(filepath.Join(here, "go.mod")); os.IsNotExist(err) {
			return here, nil
		}
	}
	out, err := r.Run("", toolEnv(), "env", "GOMOD")
	if err != nil {
		return "", fmt.Errorf("go env GOMOD: %w", err)
	}
	gomod := strings.TrimSpace(string(out))
	if gomod == "" || gomod == os.DevNull {
		return "", errors.New("not inside a Go module (no go.mod found above the current directory)")
	}
	return filepath.Dir(gomod), nil
}

func lambdaNames(root string) ([]string, error) {
	ents, err := os.ReadDir(filepath.Join(root, "rdk-managed", "lambda"))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range ents { // ReadDir sorts by name
		// Go ignores directories starting with . or _; so do we.
		if e.IsDir() && !strings.HasPrefix(e.Name(), ".") && !strings.HasPrefix(e.Name(), "_") {
			names = append(names, e.Name())
		}
	}
	return names, nil
}

// The relay is a module of its own, and each table's settings for it are beside it.
var (
	relayDir    = filepath.Join("rdk-managed", "table-relay")
	relayTables = filepath.Join(relayDir, "tables")
)

const settingsSuffix = ".json"

func isDir(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.IsDir()
}

// tableNames is the tables that send events, by the files of their settings.
func tableNames(root string) ([]string, error) {
	ents, err := os.ReadDir(filepath.Join(root, relayTables))
	if os.IsNotExist(err) {
		return nil, nil
	}
	var names []string
	for _, e := range ents { // ReadDir sorts by name
		if name, ok := strings.CutSuffix(e.Name(), settingsSuffix); ok && !e.IsDir() && !strings.HasPrefix(name, ".") {
			names = append(names, name)
		}
	}
	return names, err
}

// buildRelays compiles the relay once, and makes a zip for each table with it and the table's settings.
func buildRelays(root string, tables []string, r Runner) error {
	tmp, err := os.MkdirTemp("", "rdk-build-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	// Its go.mod can ask for a newer Go than the repository's own, and the pipeline's Go gets no other
	// by itself.
	env := append(buildEnv(), "GOTOOLCHAIN=auto")
	relay, err := compile(filepath.Join(root, relayDir), env, r, filepath.Join(tmp, "bootstrap"), ".")
	if err != nil {
		return err
	}
	dir := filepath.Join(root, ".rdk", "build")
	if err := ensureScratch(root, dir); err != nil {
		return err
	}
	for _, name := range tables {
		settings, err := os.ReadFile(filepath.Join(root, relayTables, name+settingsSuffix))
		if err != nil {
			return err
		}
		if err := writeFileAtomic(dir, name+".zip", func(w io.Writer) error {
			return writeZip(w, zipped{"bootstrap", relay}, zipped{"settings.json", settings})
		}); err != nil {
			return err
		}
	}
	return nil
}

// goGetCommand is the exact remedy for a go.mod that lacks the runtime's
// dependencies: the pinned versions, not whatever is latest.
func goGetCommand() string {
	parts := []string{"go get"}
	for _, p := range pinned {
		parts = append(parts, p.Path+"@"+p.Version)
	}
	return strings.Join(parts, " ")
}

// toolEnv is the environment for every go invocation here: the user's, with
// everything that could change the module graph or the binary pinned, so the
// same source gives the same zip on any machine. Explicit variables also win
// over the user's `go env -w` settings.
//
// GOENV is deliberately left alone: GOENV=off would also drop their
// GOPRIVATE, GOPROXY and GONOSUMDB, which a fresh CI build needs to download
// private modules.
func toolEnv() []string {
	return append(os.Environ(),
		"GOARM64=v8.0",          // v8.2+ or v9.x could use instructions Graviton2 lacks
		"GOEXPERIMENT=",         // experiments change the runtime
		"GOFIPS140=off",         // the FIPS module changes the binary
		"GOWORK=off",            // a parent go.work's replaces would change what is built
		"GOFLAGS=-mod=readonly", // replaces, not appends: other flags only add variance (-race fails), and -mod=mod would let a build edit go.mod
	)
}

// buildEnv adds the Lambda runtime's target to toolEnv.
func buildEnv() []string {
	return append(toolEnv(), "GOOS=linux", "GOARCH=arm64", "CGO_ENABLED=0")
}

// checkModule makes sure the module is ready to build the generated code
// without writing anything: `go mod tidy -diff` only prints what it would
// change, and a build never edits go.mod. The returned notes are things worth
// saying that are not failures.
func checkModule(root string, r Runner) (notes []string, err error) {
	out, runErr := r.Run(root, toolEnv(), "mod", "tidy", "-diff")
	diff := strings.TrimSpace(string(out))
	if diff == "" && runErr != nil {
		// go itself failed (no network, a handler imports a module that does
		// not exist, go not installed): the generated code is not to blame,
		// so no go get remedy.
		return nil, fmt.Errorf("go mod tidy -diff failed:\n%w", runErr)
	}
	if diff != "" {
		modDiff, sumToo := goModPart(diff)
		msg := "go.mod does not have everything the generated Lambda code needs. `go mod tidy` would change:\n" + modDiff + "\n"
		if sumToo {
			msg += "go.sum also needs updating.\n"
		}
		// Plain `go mod tidy` would pick the latest versions, not the ones
		// rdk tested the runtime against; go get pins them first.
		return nil, fmt.Errorf("%sTo fix it, run:\n  %s\n  go mod tidy", msg, goGetCommand())
	}

	// The selected version, not the require line: a replace directive decides
	// what is really built.
	args := []string{"list", "-m", "-e", "-json"}
	for _, p := range pinned {
		args = append(args, p.Path)
	}
	listOut, err := r.Run(root, toolEnv(), args...)
	if err != nil {
		return nil, fmt.Errorf("go list -m failed:\n%w", err)
	}
	selected := map[string]listedModule{}
	dec := json.NewDecoder(bytes.NewReader(listOut))
	for {
		var m listedModule
		if err := dec.Decode(&m); err == io.EOF {
			break
		} else if err != nil {
			return nil, fmt.Errorf("reading go list output: %w", err)
		}
		selected[m.Path] = m
	}

	var problems []string
	for _, p := range pinned {
		m, ok := selected[p.Path]
		if !ok || m.Error != nil || (m.Version == "" && m.Replace == nil) {
			problems = append(problems, p.Path+" is not required by go.mod")
			continue
		}
		v, via := m.Version, ""
		if m.Replace != nil {
			if m.Replace.Version == "" {
				notes = append(notes, fmt.Sprintf("%s is replaced by the local directory %s; its version is not checked", p.Path, m.Replace.Path))
				continue
			}
			v, via = m.Replace.Version, " (replaced by "+m.Replace.Path+")"
		}
		c, err := compareVersions(v, p.Version)
		if err != nil {
			problems = append(problems, fmt.Sprintf("%s is at %s%s: %v", p.Path, v, via, err))
		} else if c < 0 {
			problems = append(problems, fmt.Sprintf("%s is at %s%s, but the generated code needs %s or later%s", p.Path, v, via, p.Version, map[bool]string{true: "; remove or raise the replace directive", false: ""}[via != ""]))
		}
	}
	if len(problems) > 0 {
		return notes, fmt.Errorf("go.mod does not satisfy the generated Lambda code:\n  %s\nTo fix it, run:\n  %s\n  go mod tidy", strings.Join(problems, "\n  "), goGetCommand())
	}
	return notes, nil
}

// goModPart keeps the go.mod section of a `go mod tidy -diff` and reports
// whether there was a go.sum section, which can run to hundreds of lines.
func goModPart(diff string) (modPart string, sumToo bool) {
	var keep []string
	inSum := false
	for _, line := range strings.Split(diff, "\n") {
		if strings.HasPrefix(line, "diff ") {
			inSum = strings.Contains(line, "go.sum")
			sumToo = sumToo || inSum
		}
		if !inSum {
			keep = append(keep, line)
		}
	}
	return strings.TrimSpace(strings.Join(keep, "\n")), sumToo
}

// program is one executable of a zip, and the package that it is built from.
type program struct{ name, pkg string }

// programs is what goes in to one Lambda's zip, in this order. Lambda starts bootstrap. For
// a function with limits, which has a package of them, that is rdk's launcher, which starts
// the function.
func programs(root, lambda string) ([]program, error) {
	pkg := "./rdk-managed/lambda/" + lambda
	_, err := os.Stat(filepath.Join(root, "rdk-managed", "lambda", lambda, "limits"))
	if os.IsNotExist(err) {
		return []program{{"bootstrap", pkg}}, nil
	}
	return []program{{"bootstrap", "./rdk-managed/launcher"}, {"function", pkg}}, err
}

// buildOne compiles one Lambda and replaces its zip. A failure leaves any
// previous zip untouched.
func buildOne(root, name string, r Runner) error {
	tmp, err := os.MkdirTemp("", "rdk-build-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	all, err := programs(root, name)
	if err != nil {
		return err
	}

	var files []zipped
	for _, p := range all {
		data, err := compile(root, buildEnv(), r, filepath.Join(tmp, p.name), p.pkg)
		if err != nil {
			return err
		}
		files = append(files, zipped{p.name, data})
	}

	dir := filepath.Join(root, ".rdk", "build")
	if err := ensureScratch(root, dir); err != nil {
		return err
	}
	return writeFileAtomic(dir, name+".zip", func(w io.Writer) error { return writeZip(w, files...) })
}

// compile builds one program for Lambda, and returns it.
func compile(dir string, env []string, r Runner, bin, pkg string) ([]byte, error) {
	out, err := r.Run(dir, env, "build", "-trimpath", "-buildvcs=false", "-tags", "lambda.norpc",
		"-ldflags=-s -w -buildid=", "-o", bin, pkg)
	if err != nil {
		msg := "go build failed:\n" + strings.TrimSpace(err.Error())
		if o := strings.TrimSpace(string(out)); o != "" {
			msg += "\n" + o
		}
		return nil, errors.New(msg)
	}
	return os.ReadFile(bin)
}

// ensureScratch creates dir and, if .rdk lacks it, rdk's self-ignoring
// .gitignore so build output never reaches git.
func ensureScratch(root, dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	gi := filepath.Join(root, ".rdk", ".gitignore")
	if b, err := os.ReadFile(gi); err == nil && string(b) == scratchGitignore {
		return nil
	}
	return writeFileAtomic(filepath.Join(root, ".rdk"), ".gitignore", func(w io.Writer) error {
		_, err := io.WriteString(w, scratchGitignore)
		return err
	})
}

// writeFileAtomic writes dir/name through a temp file in dir and a rename, so
// a reader (Terraform) never sees a half-written file.
func writeFileAtomic(dir, name string, write func(io.Writer) error) (err error) {
	f, err := os.CreateTemp(dir, "."+name+".tmp-")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			f.Close()
			os.Remove(f.Name())
		}
	}()
	if err = write(f); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if err = os.Chmod(f.Name(), 0o644); err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(dir, name))
}

// zipped is one file of a zip.
type zipped struct {
	name string
	data []byte
}

// writeZip writes a zip holding exactly these files, each executable, that is a pure
// function of the bytes: fixed time, fixed mode, no wall clock. The same
// binaries therefore always give the same archive (for one Go toolchain, whose
// deflate output is stable), so Terraform sees no change on a rebuild.
func writeZip(w io.Writer, files ...zipped) error {
	zw := zip.NewWriter(w)
	for _, f := range files {
		h := &zip.FileHeader{
			Name:     f.name,
			Method:   zip.Deflate,
			Modified: time.Date(1980, 1, 1, 0, 0, 0, 0, time.UTC),
		}
		h.SetMode(0o755) // also pins the creator OS to Unix, whatever runs this
		fw, err := zw.CreateHeader(h)
		if err != nil {
			return err
		}
		if _, err := fw.Write(f.data); err != nil {
			return err
		}
	}
	return zw.Close()
}
