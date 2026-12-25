//go:build ignore

// build.go bumps the version, builds, installs and packages the apps in one script (the wails3 skill standard).
// It calls wails3, npm and git. It runs from the repository root (it moves there when called from elsewhere).
//
//	go run ./_cmd/build.go version                 print the current version (-next: next version, -all: where versionup goes)
//	go run ./_cmd/build.go versionup               bump the version, apply the build info and commit it (patch +1 if tag v+current exists; no tag)
//	go run ./_cmd/build.go versionup minor         bump minor (also major or 1.2.3; patch is the same as no argument)
//	go run ./_cmd/build.go sync                    apply the build info without bumping (no commit)
//	go run ./_cmd/build.go check                   check that the build info matches version (CI, before tagging)
//	go run ./_cmd/build.go install                 build all apps, stop running ones and copy them (-only, -dest; shows next+Local)
//	go run ./_cmd/build.go deploy                  versionup -> build -> copy -> tag v+version (repositories with ciTags = false; -dest)
//	go run ./_cmd/build.go dist                    make the release zips in dist/
//	go run ./_cmd/build.go audit                   run npm audit fix in every frontend and commit only package.json and the lock
//	go run ./_cmd/build.go audit -check            only run npm audit (changes nothing)
//	go run ./_cmd/build.go ldflags -next -label Local -commit   print the -X flags to embed (for build/<OS>/Taskfile.yml)
//
// The single source of the version is the one line in versionFile. versionup and sync copy it to each app's version,
// build/config.yml, frontend/package.json and package-lock.json, and regenerate the OS files (info.json, Info.plist...) with wails3 update build-assets.
//
// Personal values (copy destinations) go in _cmd/local.env as KEY=VALUE, outside Git (a worktree reads the main checkout's file).
//
//	DEPLOY_DEST=D:/Program Files/kicho          destination for install and deploy (all apps)
//	DEPLOY_DEST_KICHO=D:/tmp/kicho              per app (DEPLOY_DEST_ + upper-case name)
//
// install, deploy, dist and audit (except -check) do not run in a worktree by default, because wails3 build and npm rewrite node_modules
// (a worktree's node_modules is a junction to the main checkout; npm install replaces it with a real directory. See worktreeBuild).
//
// Standard library only (it runs with go run, so it must not add module dependencies).
//
// kicho: 元は wails3 スキルのひな形（templates/build.go）。ひな形から変えた所には「kicho:」を付けてある:
//   - 版はライブラリのもので、アプリの外（_cmd/version）に置く。アプリごとの version は無い

package main

import (
	"archive/zip"
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
)

// ---------------------------------------------------------------------------
// ★ Only this block changes per repository

const (
	// 版の唯一の正。ライブラリ kicho の版で、ルートの version.go が埋め込む（kicho.Version）。
	// _cmd/kicho は動作確認用のアプリで、自分の版を持たずにこれを名乗る
	versionFile = "_cmd/version"
	// zip の名前とコミットのメッセージに使う名前
	repoName = "kicho"
	// CI（release.yml）が無いので、deploy がビルドとコピーのあとに手元でタグを打つ（push しない）
	ciTags = false
	// 版上げのコミットのメッセージ。%[1]s が repoName、%[2]s が版
	commitMessage = "chore: %[1]s %[2]s のビルド情報を反映する"
	// ビルド情報のコミットの 2 行目（空なら付けない）
	commitTrailer = "Glory to mankind."
	// true なら worktree でも install・deploy・dist・audit を動かす。
	// worktree の frontend/node_modules が本体へのジャンクションのとき、wails3 build と npm が実体のフォルダに置き換えて壊すので false
	worktreeBuild = false
)

// _cmd/ の下の Wails のアプリ
var apps = []App{
	{
		Name: "kicho",
		Dir:  "_cmd/kicho",
		// wails3 update build-assets の -name（build/config.yml の productName と同じ）
		Product: "kicho",
	},
}

// ---------------------------------------------------------------------------

// App is one Wails app under _cmd/
type App struct {
	Name         string  // name for -only; exe name (-binaryname of wails3 update build-assets, APP_NAME in Taskfile.yml)
	Dir          string  // directory with Taskfile.yml (from the root)
	Product      string  // -name of wails3 update build-assets (not read from config.yml)
	MacTask      string  // wails3 task that makes the macOS package; wails3 package if empty
	MacUniversal bool    // the macOS package is universal (changes the zip name and how Extras are built)
	Extras       []Extra // Go executables to put in the same bin/ (not Wails; CLIs etc.)
}

// Extra is a Go executable that is not Wails. Built with CGO_ENABLED=0, with the version passed by -X
type Extra struct {
	Name       string // exe name
	Pkg        string // package passed to go build (from the root)
	VersionVar string // variable that receives the version (-X <VersionVar>=<version>); not passed if empty
}

// buildInfoFiles are the files versionup and sync may rewrite (relative to the app directory). Only existing ones are committed
var buildInfoFiles = []string{
	"version",
	"build/config.yml",
	"build/darwin/Info.plist",
	"build/darwin/Info.dev.plist",
	"build/darwin/icons.icns",
	"build/linux/desktop",
	"build/linux/nfpm/nfpm.yaml",
	"build/windows/info.json",
	"build/windows/icon.ico",
	"build/windows/nsis/wails_tools.nsh",
	"build/windows/wails.exe.manifest",
	"frontend/package.json",
	"frontend/package-lock.json",
}

const usage = `usage: go run ./_cmd/build.go <command> [args]

commands:
  version [-next|-all]            print the current version (-next: next version, -all: tag status and where versionup goes)
  versionup [minor|major|X.Y.Z]   bump the version, apply the build info and commit (no argument: patch +1 if released; no tag)
  sync                            apply the build info without bumping (no commit)
  check                           check that the build info matches version
  install [-only name] [-dest dir]  build, stop running apps and copy them (shows next+Local)
  deploy [minor|major|X.Y.Z] [-dest dir]  versionup -> build -> copy -> tag v+version (when ciTags = false)
  dist                            make the release zips in dist/
  audit [-check] [npm args]       npm audit fix and commit only package.json and the lock (-check: only look)
  ldflags [-next] [-label L] [-commit]  print the -X flags to embed
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	if err := toRoot(); err != nil {
		fail(err)
	}
	cmd, args := os.Args[1], os.Args[2:]
	var err error
	switch cmd {
	case "version":
		err = cmdVersion(args)
	case "versionup":
		err = cmdVersionup(args)
	case "sync":
		err = cmdSync(args)
	case "check":
		err = cmdCheck(args)
	case "install":
		err = cmdInstall(args)
	case "deploy":
		err = cmdDeploy(args)
	case "dist":
		err = cmdDist(args)
	case "audit":
		err = cmdAudit(args)
	case "ldflags":
		err = cmdLdflags(args)
	case "help", "-h", "--help":
		fmt.Print(usage)
	default:
		fmt.Fprint(os.Stderr, usage)
		err = fmt.Errorf("unknown command: %s", cmd)
	}
	if err != nil {
		fail(err)
	}
}

func fail(err error) {
	fmt.Fprintf(os.Stderr, "build.go: %v\n", err)
	os.Exit(1)
}

// toRoot moves to the repository root (versionFile and the like are relative to it)
func toRoot() error {
	out, err := exec.Command("git", "rev-parse", "--show-toplevel").Output()
	if err != nil {
		return fmt.Errorf("run this inside a git repository: %w", err)
	}
	return os.Chdir(strings.TrimSpace(string(out)))
}

// ---------------------------------------------------------------------------
// version

func cmdVersion(args []string) error {
	fl := flag.NewFlagSet("version", flag.ExitOnError)
	next := fl.Bool("next", false, "print the next version (patch +1 if tag v+current exists, otherwise the current one)")
	all := fl.Bool("all", false, "print the current version, tag status and where versionup goes")
	fl.Parse(args)
	v, err := currentVersion()
	if err != nil {
		return err
	}
	if *all {
		return printVersionAll(v)
	}
	if *next {
		if v, err = nextVersion(v); err != nil {
			return err
		}
	}
	fmt.Println(v)
	return nil
}

// printVersionAll prints the state of the current version and where versionup goes
func printVersionAll(v ver) error {
	tagged, err := tagExists(v)
	if err != nil {
		return err
	}
	next, err := nextVersion(v)
	if err != nil {
		return err
	}
	released, err := releasedVersions()
	if err != nil {
		return err
	}
	last := "-"
	if len(released) > 0 {
		last = "v" + released[0].String()
	}
	minor, err := raiseVersion(v, ver.addMinor)
	if err != nil {
		return err
	}
	major, err := raiseVersion(v, ver.addMajor)
	if err != nil {
		return err
	}

	state := "unreleased"
	if tagged {
		state = "released"
	}
	fmt.Printf("current:          %s (%s)\n", v, state)
	fmt.Printf("released:        %s\n", last)
	fmt.Printf("versionup:        %s\n", next)
	fmt.Printf("versionup minor:  %s\n", minor)
	fmt.Printf("versionup major:  %s\n", major)
	return nil
}

// ---------------------------------------------------------------------------
// versionup, sync

func cmdVersionup(args []string) error {
	fl := flag.NewFlagSet("versionup", flag.ExitOnError)
	fl.Parse(args)
	to, err := bumpAndCommit(fl.Arg(0))
	if err != nil {
		return err
	}
	if ciTags {
		fmt.Printf("tag: skipped (CI tags v%s; add the release label to the PR to release it)\n", to)
	} else {
		fmt.Printf("tag: skipped (deploy tags v%s after building and copying)\n", to)
	}
	return nil
}

// bumpAndCommit decides the version, applies the build info and commits only those files (no tag).
// arg is "", patch (patch +1 if released, otherwise keep the current version), minor, major or X.Y.Z
func bumpAndCommit(arg string) (ver, error) {
	// Stop if build-info files have uncommitted changes; they would be committed too
	files := existingBuildInfoFiles()
	if dirty := changedFiles(files); len(dirty) > 0 {
		msg := "build-info files have uncommitted changes. Commit or revert them first:\n  " + strings.Join(dirty, "\n  ")
		for _, f := range dirty {
			if strings.HasSuffix(f, "package-lock.json") {
				// npm install inside wails3 build can rewrite the lock (different npm versions, range resolution)
				msg += "\npackage-lock.json: commit it if the change is intended (npm audit fix etc.); if a build just rewrote it, revert with git checkout -- <path>"
				break
			}
		}
		return ver{}, errors.New(msg)
	}

	if ciTags {
		// CI creates the tags, so fetch them from GitHub first (otherwise a released version could be reused)
		if err := run("", "git", "fetch", "--tags", "--quiet"); err != nil {
			fmt.Fprintln(os.Stderr, "warning: git fetch --tags failed; deciding the version from local tags only")
		}
	}

	now, err := currentVersion()
	if err != nil {
		return ver{}, err
	}
	var to ver
	switch arg {
	case "", "patch":
		// Do not skip a version that has not been released yet (no tag)
		if to, err = nextVersion(now); err != nil {
			return ver{}, err
		}
	case "minor":
		if to, err = raiseVersion(now, ver.addMinor); err != nil {
			return ver{}, err
		}
	case "major":
		if to, err = raiseVersion(now, ver.addMajor); err != nil {
			return ver{}, err
		}
	default:
		if to, err = parseVer(arg); err != nil {
			return ver{}, err
		}
	}
	if exists, err := tagExists(to); err != nil {
		return ver{}, err
	} else if exists {
		return ver{}, fmt.Errorf("tag v%s already exists; give a version (go run ./_cmd/build.go versionup X.Y.Z)", to)
	}
	fmt.Printf("version: %s -> %s\n", now, to)
	if to == now && (arg == "minor" || arg == "major") {
		fmt.Printf("note: %s has not been released yet, so it is kept (give X.Y.Z to use another version)\n", now)
	}

	// From here on, revert the rewritten build info on failure (it was clean at the start, checked above)
	undo := func(cause error) error {
		dirty := changedFiles(files)
		if len(dirty) == 0 {
			return cause
		}
		fmt.Fprintln(os.Stderr, "undo: reverting the rewritten build info")
		return errors.Join(cause, run("", "git", append([]string{"checkout", "HEAD", "--"}, dirty...)...))
	}
	if err := writeBuildInfo(to); err != nil {
		return ver{}, undo(err)
	}

	changed := changedFiles(files)
	if len(changed) == 0 {
		fmt.Println("build info: no changes")
		return to, nil
	}
	cmd := []string{"commit", "-m", fmt.Sprintf(commitMessage, repoName, to)}
	if commitTrailer != "" {
		cmd = append(cmd, "-m", commitTrailer)
	}
	cmd = append(cmd, "--")
	cmd = append(cmd, changed...)
	if err := run("", "git", cmd...); err != nil {
		return ver{}, undo(err)
	}
	return to, nil
}

func cmdSync(args []string) error {
	fl := flag.NewFlagSet("sync", flag.ExitOnError)
	fl.Parse(args)
	v, err := currentVersion()
	if err != nil {
		return err
	}
	fmt.Println("version:", v)
	return writeBuildInfo(v)
}

// writeBuildInfo copies the version to each file and regenerates the build info
func writeBuildInfo(v ver) error {
	// Write config.yml and package.json first and the version file last (a failure leaves no mismatch)
	type edit struct {
		path string
		rg   *regexp.Regexp
	}
	var edits []edit
	for _, a := range apps {
		edits = append(edits, edit{filepath.Join(a.Dir, "build", "config.yml"), configRg})
		if p := filepath.Join(a.Dir, "frontend", "package.json"); fileExists(p) {
			edits = append(edits, edit{p, packRg})
		}
	}
	outs := make([][]byte, len(edits))
	for i, e := range edits {
		out, err := replaceVersion(e.path, e.rg, v)
		if err != nil {
			return err
		}
		outs[i] = out
	}
	for i, e := range edits {
		if err := os.WriteFile(e.path, outs[i], 0644); err != nil {
			return err
		}
	}
	for _, a := range apps {
		p := filepath.Join(a.Dir, "version")
		if p != filepath.FromSlash(versionFile) && !fileExists(p) {
			continue
		}
		if err := os.WriteFile(p, []byte(v.String()+"\n"), 0644); err != nil {
			return err
		}
	}
	if err := os.WriteFile(versionFile, []byte(v.String()+"\n"), 0644); err != nil {
		return err
	}

	for _, a := range apps {
		// Match package-lock.json to package.json. npm install --package-lock-only rewrites other lines
		// depending on the npm version (npm 10 drops libc), so only the two version lines are replaced
		if p := filepath.Join(a.Dir, "frontend", "package-lock.json"); fileExists(p) {
			if err := writeLockVersion(p, v); err != nil {
				return err
			}
		}
		// wails3 update build-assets may also regenerate other files under build/ (Taskfile.yml etc.),
		// so restore the files that were clean before and are not build info
		before := dirtySet(filepath.Join(a.Dir, "build"))
		// Even on failure, restore the files that are not build info before returning
		updateErr := run(a.Dir, "wails3", "update", "build-assets",
			"-name", a.Product, "-binaryname", a.Name, "-config", "build/config.yml", "-dir", "build")
		keep := map[string]bool{}
		for _, f := range buildInfoFiles {
			keep[filepath.ToSlash(filepath.Join(a.Dir, f))] = true
		}
		for f := range dirtySet(filepath.Join(a.Dir, "build")) {
			if before[f] || keep[f] {
				continue
			}
			fmt.Printf("restore: %s (rewritten by build-assets, but not build info)\n", f)
			if err := run("", "git", "checkout", "--", f); err != nil {
				return errors.Join(updateErr, err)
			}
		}
		if updateErr != nil {
			return updateErr
		}
	}
	return nil
}

// ---------------------------------------------------------------------------
// check

func cmdCheck(args []string) error {
	v, err := currentVersion()
	if err != nil {
		return err
	}
	var ng []string
	for _, a := range apps {
		for _, f := range []string{
			"build/config.yml",
			"build/windows/info.json",
			"build/darwin/Info.plist",
			"build/linux/nfpm/nfpm.yaml",
			"frontend/package.json",
		} {
			p := filepath.Join(a.Dir, f)
			b, err := os.ReadFile(p)
			if errors.Is(err, fs.ErrNotExist) {
				continue
			} else if err != nil {
				return err
			}
			if !strings.Contains(string(b), v.String()) {
				ng = append(ng, filepath.ToSlash(p))
			}
		}
	}
	if len(ng) > 0 {
		for _, p := range ng {
			// GitHub Actions marks the file
			fmt.Printf("::error file=%s::version %s is missing. Run go run ./_cmd/build.go sync locally (versionup to bump)\n", p, v)
		}
		return fmt.Errorf("build info does not match version (%s)", v)
	}
	fmt.Printf("check: ok(%s)\n", v)
	return nil
}

// ---------------------------------------------------------------------------
// install

func cmdInstall(args []string) error {
	fl := flag.NewFlagSet("install", flag.ExitOnError)
	only := fl.String("only", "", "only this app (app name)")
	dest := fl.String("dest", "", "destination (overrides DEPLOY_DEST in local.env)")
	fl.Parse(args)

	targets, err := selectApps(*only)
	if err != nil {
		return err
	}
	if err := checkNotWorktree(); err != nil {
		return err
	}
	// Resolve every destination first (rather than finding a missing one after building)
	dests, err := resolveDests(targets, *dest)
	if err != nil {
		return err
	}
	v, err := currentVersion()
	if err != nil {
		return err
	}
	// LOCAL=true makes the display "next+Local" if the Taskfile supports it (ignored otherwise)
	if err := buildApps(targets, v, "LOCAL=true"); err != nil {
		return err
	}
	return copyApps(targets, dests)
}

// cmdDeploy releases a repository without CI. After the same bump and commit as versionup,
// it builds every app with plain wails3 build (no label), copies them, and finally tags v+version (does not push).
// On failure (including Ctrl+C) it undoes the version commit it made, so fix the cause and rerun with the same arguments
func cmdDeploy(args []string) error {
	fl := flag.NewFlagSet("deploy", flag.ExitOnError)
	dest := fl.String("dest", "", "destination (overrides DEPLOY_DEST in local.env)")
	fl.Parse(args)
	// Allow flags after the version too, as in deploy minor -dest x
	arg := fl.Arg(0)
	if fl.NArg() > 1 {
		fl.Parse(fl.Args()[1:])
		if fl.NArg() > 0 {
			return fmt.Errorf("deploy: extra arguments: %s", strings.Join(fl.Args(), " "))
		}
	}

	if ciTags {
		return errors.New("CI creates the tags in this repository (ciTags = true). Use versionup to bump and install to install locally")
	}
	if err := checkNotWorktree(); err != nil {
		return err
	}
	// Stop on uncommitted changes so the tagged commit matches what is built
	if st, err := exec.Command("git", "status", "--porcelain", "--untracked-files=no").Output(); err != nil {
		return fmt.Errorf("git status: %w", err)
	} else if s := strings.TrimRight(string(st), "\n"); s != "" {
		return fmt.Errorf("there are uncommitted changes. Commit or revert them first (so the tagged commit matches the build):\n%s", s)
	}
	// The version is shared by all apps, so install them all (no -only)
	dests, err := resolveDests(apps, *dest)
	if err != nil {
		return err
	}

	// Catch Ctrl+C so build.go outlives the running command (which Ctrl+C ends) and can roll back
	interrupt := make(chan os.Signal, 1)
	signal.Notify(interrupt, os.Interrupt)

	from, err := currentVersion()
	if err != nil {
		return err
	}
	before, err := headCommit()
	if err != nil {
		return err
	}
	to, err := bumpAndCommit(arg)
	if err != nil {
		return err
	}
	bumped, err := headCommit()
	if err != nil {
		return err
	}
	if err := release(to, dests, interrupt); err != nil {
		if bumped == before {
			return err
		}
		return errors.Join(err, rollbackBump(before, bumped, from))
	}
	fmt.Printf("deploy: v%s\n", to)
	// Report files rewritten by npm install inside wails3 build (the lock etc.; not committed)
	if st, err := exec.Command("git", "status", "--porcelain", "--untracked-files=no").Output(); err == nil && len(strings.TrimSpace(string(st))) > 0 {
		fmt.Fprintf(os.Stderr, "warning: the build rewrote files. If not intended, revert with git checkout -- <path>:\n%s", st)
	}
	return nil
}

// release is the rest of deploy after the version bump (build -> copy -> tag)
func release(v ver, dests map[string]string, interrupt <-chan os.Signal) error {
	steps := []func() error{
		func() error { return buildApps(apps, v) },
		func() error { return copyApps(apps, dests) },
		func() error { return run("", "git", "tag", "v"+v.String()) },
	}
	for _, step := range steps {
		select {
		case <-interrupt:
			return errors.New("interrupted")
		default:
		}
		if err := step(); err != nil {
			return err
		}
	}
	return nil
}

// rollbackBump undoes the version commit made by deploy (before -> bumped).
// It uses git reset --keep, not --hard, so files edited during the build are not lost
// (git stops without doing anything if a file to be reverted has uncommitted changes)
func rollbackBump(before, bumped string, from ver) error {
	fmt.Fprintf(os.Stderr, "rollback: undoing the version commit %s\n", bumped)
	if now, err := headCommit(); err != nil {
		return err
	} else if now != bumped {
		// Do not suggest git reset here (it would also drop the later commits)
		return errors.New("other commits were made after the version commit, so it is not undone. Run deploy without arguments to continue with this version")
	}
	undo := func() error {
		out, err := exec.Command("git", "diff", "--name-only", before, bumped).Output()
		if err != nil {
			return fmt.Errorf("git diff: %w", err)
		}
		// npm install inside the build may rewrite package-lock.json only. It is machine-written, so revert it
		dirty := changedFiles(strings.Fields(string(out)))
		for _, f := range dirty {
			if !strings.HasSuffix(f, "package-lock.json") {
				return fmt.Errorf("files of the version commit have uncommitted changes: %s", strings.Join(dirty, ", "))
			}
		}
		if len(dirty) > 0 {
			if err := run("", "git", append([]string{"checkout", "HEAD", "--"}, dirty...)...); err != nil {
				return err
			}
		}
		return run("", "git", "reset", "--keep", before)
	}
	if err := undo(); err != nil {
		return fmt.Errorf("could not undo the version commit (%w).\nTo go back, clear those changes and run git reset --keep %s; or run deploy without arguments to continue with this version", err, before)
	}
	fmt.Fprintf(os.Stderr, "rollback: the version is back to %s. Fix the cause and run it again with the same arguments\n", from)
	return nil
}

func headCommit() (string, error) {
	out, err := exec.Command("git", "rev-parse", "HEAD").Output()
	if err != nil {
		return "", fmt.Errorf("git rev-parse HEAD: %w", err)
	}
	return strings.TrimSpace(string(out)), nil
}

// resolveDests picks each app's destination: -dest > DEPLOY_DEST_<NAME> > DEPLOY_DEST
func resolveDests(targets []App, dest string) (map[string]string, error) {
	env, envPath := loadLocalEnv()
	dests := map[string]string{}
	for _, a := range targets {
		d := dest
		if d == "" {
			d = env["DEPLOY_DEST_"+strings.ToUpper(strings.ReplaceAll(a.Name, "-", "_"))]
		}
		if d == "" {
			d = env["DEPLOY_DEST"]
		}
		if d == "" {
			where := "_cmd/local.env"
			if envPath != "" {
				where = envPath
			}
			return nil, fmt.Errorf("no destination. Write DEPLOY_DEST=<dir> in %s or pass -dest", where)
		}
		dests[a.Name] = d
	}
	return dests, nil
}

// buildApps builds each app with wails3 build (plus vars) and its Extras
func buildApps(targets []App, v ver, vars ...string) error {
	for _, a := range targets {
		if err := run(a.Dir, "wails3", append([]string{"build"}, vars...)...); err != nil {
			return err
		}
		if err := buildExtras(a, v, false); err != nil {
			return err
		}
	}
	return nil
}

// copyApps stops running apps and copies each app's bin/ to its destination
func copyApps(targets []App, dests map[string]string) error {
	for _, a := range targets {
		stopApp(a.Name)
		for _, e := range a.Extras {
			stopApp(e.Name)
		}
		d := dests[a.Name]
		fmt.Printf("copy: %s/bin -> %s\n", a.Dir, d)
		if err := copyDir(filepath.Join(a.Dir, "bin"), d); err != nil {
			return err
		}
	}
	return nil
}

// stopApp ends a running exe (a running exe cannot be overwritten). Not running is not an error
func stopApp(name string) {
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.Command("taskkill", "/F", "/IM", name+".exe")
	} else {
		cmd = exec.Command("pkill", "-x", name)
	}
	if cmd.Run() == nil {
		fmt.Println("stop:", name)
	}
}

// ---------------------------------------------------------------------------
// dist

func cmdDist(args []string) error {
	fl := flag.NewFlagSet("dist", flag.ExitOnError)
	fl.Parse(args)
	if err := checkNotWorktree(); err != nil {
		return err
	}

	v, err := currentVersion()
	if err != nil {
		return err
	}
	if err := os.MkdirAll("dist", 0755); err != nil {
		return err
	}
	for _, a := range apps {
		mac := runtime.GOOS == "darwin"
		switch {
		case mac && a.MacTask != "":
			err = run(a.Dir, "wails3", "task", a.MacTask)
		case mac:
			err = run(a.Dir, "wails3", "package")
		default:
			err = run(a.Dir, "wails3", "build")
		}
		if err != nil {
			return err
		}
		universal := mac && a.MacUniversal
		if err := buildExtras(a, v, universal); err != nil {
			return err
		}

		arch := runtime.GOARCH
		if universal {
			arch = "universal"
		}
		name := repoName
		if len(apps) > 1 {
			name = a.Name
		}
		zipPath := filepath.Join("dist", fmt.Sprintf("%s-%s_%s_%s.zip", name, v, runtime.GOOS, arch))
		bin := filepath.Join(a.Dir, "bin")
		if mac {
			// ditto keeps the .app's extended attributes, symlinks and signature.
			// Only the .app and Extras go in (bin/ also holds the bare exe from before packaging)
			if err := zipMac(bin, a, zipPath); err != nil {
				return err
			}
		} else if err := zipDir(bin, zipPath); err != nil {
			return err
		}
		fmt.Println("dist:", zipPath)
	}
	return nil
}

func zipMac(bin string, a App, zipPath string) error {
	stage, err := os.MkdirTemp("", "dist-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	entries, err := os.ReadDir(bin)
	if err != nil {
		return err
	}
	extras := map[string]bool{}
	for _, e := range a.Extras {
		extras[e.Name] = true
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".app") || extras[e.Name()] {
			if err := run("", "ditto", filepath.Join(bin, e.Name()), filepath.Join(stage, e.Name())); err != nil {
				return err
			}
		}
	}
	return run("", "ditto", "-c", "-k", "--sequesterRsrc", stage, zipPath)
}

// zipDir zips the contents of dir without the parent folder
func zipDir(dir, zipPath string) error {
	f, err := os.Create(zipPath)
	if err != nil {
		return err
	}
	defer f.Close()
	zw := zip.NewWriter(f)
	err = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		h, err := zip.FileInfoHeader(info)
		if err != nil {
			return err
		}
		h.Name = filepath.ToSlash(rel)
		h.Method = zip.Deflate
		w, err := zw.CreateHeader(h)
		if err != nil {
			return err
		}
		src, err := os.Open(p)
		if err != nil {
			return err
		}
		defer src.Close()
		_, err = io.Copy(w, src)
		return err
	})
	if err != nil {
		zw.Close()
		return err
	}
	return zw.Close()
}

// buildExtras builds the non-Wails executables into the app's bin/
func buildExtras(a App, v ver, universal bool) error {
	bin := filepath.Join(a.Dir, "bin")
	for _, e := range a.Extras {
		ldflags := "-s -w"
		if e.VersionVar != "" {
			ldflags += " -X " + e.VersionVar + "=" + v.String()
		}
		build := func(goarch, out string) error {
			cmd := exec.Command("go", "build", "-trimpath", "-buildvcs=false", "-ldflags", ldflags, "-o", out, e.Pkg)
			cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
			if goarch != "" {
				cmd.Env = append(cmd.Env, "GOARCH="+goarch)
			}
			cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
			fmt.Println(">", strings.Join(cmd.Args, " "))
			if err := cmd.Run(); err != nil {
				return fmt.Errorf("go build %s: %w", e.Pkg, err)
			}
			return nil
		}
		out := filepath.Join(bin, e.Name)
		if runtime.GOOS == "windows" {
			out += ".exe"
		}
		if !universal {
			if err := build("", out); err != nil {
				return err
			}
			continue
		}
		// universal: join arm64 and amd64 with lipo. Joining drops the signature, so sign ad hoc again
		// (an unsigned arm64 executable does not start)
		if err := build("arm64", out+"-arm64"); err != nil {
			return err
		}
		if err := build("amd64", out+"-amd64"); err != nil {
			return err
		}
		if err := run("", "lipo", "-create", "-output", out, out+"-arm64", out+"-amd64"); err != nil {
			return err
		}
		os.Remove(out + "-arm64")
		os.Remove(out + "-amd64")
		if err := run("", "codesign", "--force", "--sign", "-", out); err != nil {
			return err
		}
	}
	return nil
}

// ---------------------------------------------------------------------------
// audit

// cmdAudit runs npm audit fix in every app's frontend and commits only the changed package.json and package-lock.json.
// Remaining args go to npm as is (e.g. audit --force). npm audit fix exits non-zero when vulnerabilities remain, but this continues to the commit
func cmdAudit(args []string) error {
	fl := flag.NewFlagSet("audit", flag.ExitOnError)
	check := fl.Bool("check", false, "only run npm audit (changes nothing)")
	fl.Parse(args)

	var fronts, files []string
	for _, a := range apps {
		dir := filepath.Join(a.Dir, "frontend")
		if !fileExists(filepath.Join(dir, "package.json")) {
			continue
		}
		fronts = append(fronts, dir)
		for _, f := range []string{"package.json", "package-lock.json"} {
			if p := filepath.ToSlash(filepath.Join(dir, f)); fileExists(p) {
				files = append(files, p)
			}
		}
	}
	if len(fronts) == 0 {
		return errors.New("no app has frontend/package.json")
	}

	if *check {
		for _, dir := range fronts {
			// Exits non-zero when there are vulnerabilities, so not an error
			if err := run(dir, "npm", append([]string{"audit"}, fl.Args()...)...); err != nil {
				fmt.Println("(vulnerabilities found)")
			}
		}
		return nil
	}

	if err := checkNotWorktree(); err != nil {
		return err
	}
	// Do not mix earlier changes (a lock rewritten by a build etc.) into the audit commit
	if dirty := changedFiles(files); len(dirty) > 0 {
		return fmt.Errorf("package.json / package-lock.json have uncommitted changes. Commit them or revert with git checkout -- <path>:\n  %s", strings.Join(dirty, "\n  "))
	}

	for _, dir := range fronts {
		if err := run(dir, "npm", append([]string{"audit", "fix"}, fl.Args()...)...); err != nil {
			fmt.Fprintf(os.Stderr, "warning: %s: vulnerabilities remain that cannot be fixed (check with npm audit)\n", dir)
		}
	}

	changed := changedFiles(files)
	if len(changed) == 0 {
		fmt.Println("audit: no changes")
		return nil
	}
	cmd := []string{"commit", "-m", "chore: npm audit fix"}
	if commitTrailer != "" {
		cmd = append(cmd, "-m", commitTrailer)
	}
	cmd = append(cmd, "--")
	cmd = append(cmd, changed...)
	return run("", "git", cmd...)
}

// ---------------------------------------------------------------------------
// ldflags (called by build/<OS>/Taskfile.yml; shows "next+DEV" / "next+Local". The label's spelling comes from -label in the Taskfile)

func cmdLdflags(args []string) error {
	fl := flag.NewFlagSet("ldflags", flag.ExitOnError)
	next := fl.Bool("next", false, "embed the next version")
	label := fl.String("label", "", "label appended after + (DEV / Local)")
	commit := fl.Bool("commit", false, "embed the built commit")
	fl.Parse(args)

	var flags []string
	if *next {
		v, err := currentVersion()
		if err != nil {
			return err
		}
		if v, err = nextVersion(v); err != nil {
			return err
		}
		flags = append(flags, "-X main.buildVersion="+v.String())
	}
	if *label != "" {
		flags = append(flags, "-X main.buildLabel="+*label)
	}
	if *commit {
		if out, err := exec.Command("git", "rev-parse", "--short", "HEAD").Output(); err == nil {
			id := strings.TrimSpace(string(out))
			if st, err := exec.Command("git", "status", "--porcelain", "--untracked-files=no").Output(); err == nil && len(strings.TrimSpace(string(st))) > 0 {
				id += "-dirty"
			}
			flags = append(flags, "-X main.buildCommit="+id)
		}
	}
	fmt.Print(strings.Join(flags, " "))
	return nil
}

// ---------------------------------------------------------------------------
// version

type ver struct{ major, minor, patch int }

func (v ver) String() string { return fmt.Sprintf("%d.%d.%d", v.major, v.minor, v.patch) }
func (v ver) addPatch() ver  { return ver{v.major, v.minor, v.patch + 1} }
func (v ver) addMinor() ver  { return ver{v.major, v.minor + 1, 0} }
func (v ver) addMajor() ver  { return ver{v.major + 1, 0, 0} }

// less reports whether v is older than o
func (v ver) less(o ver) bool {
	if v.major != o.major {
		return v.major < o.major
	}
	if v.minor != o.minor {
		return v.minor < o.minor
	}
	return v.patch < o.patch
}

func parseVer(s string) (ver, error) {
	s = strings.TrimPrefix(strings.TrimSpace(s), "v")
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return ver{}, fmt.Errorf("version must be X.Y.Z: %q", s)
	}
	var n [3]int
	for i, p := range parts {
		x, err := strconv.Atoi(p)
		if err != nil || x < 0 {
			return ver{}, fmt.Errorf("version must be X.Y.Z: %q", s)
		}
		n[i] = x
	}
	return ver{n[0], n[1], n[2]}, nil
}

func currentVersion() (ver, error) {
	b, err := os.ReadFile(versionFile)
	if err != nil {
		return ver{}, err
	}
	v, err := parseVer(string(b))
	if err != nil {
		return ver{}, fmt.Errorf("%s: %w", versionFile, err)
	}
	return v, nil
}

// nextVersion returns patch +1 if tag v+current exists (= released), otherwise the current version
func nextVersion(now ver) (ver, error) {
	exists, err := tagExists(now)
	if err != nil || !exists {
		return now, err
	}
	return now.addPatch(), nil
}

// raiseVersion returns the version with minor or major bumped. If the current version is unreleased (no tag), it counts from
// the last released version and keeps the current one when it is already that far (retrying deploy minor must not bump twice)
func raiseVersion(now ver, up func(ver) ver) (ver, error) {
	exists, err := tagExists(now)
	if err != nil || exists {
		return up(now), err
	}
	released, err := releasedVersions()
	if err != nil {
		return ver{}, err
	}
	for _, r := range released {
		if !r.less(now) {
			continue
		}
		if to := up(r); now.less(to) {
			return to, nil
		}
		return now, nil
	}
	return up(now), nil
}

// releasedVersions returns the versions that have a v+version tag, newest first
func releasedVersions() ([]ver, error) {
	out, err := exec.Command("git", "tag", "--list", "v*", "--sort=-v:refname").Output()
	if err != nil {
		return nil, fmt.Errorf("git tag --list: %w", err)
	}
	var vs []ver
	for _, t := range strings.Fields(string(out)) {
		if v, err := parseVer(t); err == nil {
			vs = append(vs, v)
		}
	}
	return vs, nil
}

func tagExists(v ver) (bool, error) {
	tag := "v" + v.String()
	out, err := exec.Command("git", "tag", "--list", tag).Output()
	if err != nil {
		return false, fmt.Errorf("git tag --list %s: %w", tag, err)
	}
	return strings.TrimSpace(string(out)) == tag, nil
}

// Replaces only the value, keeping indentation, trailing comments and line endings.
// Lines must start with whitespace only, so the commented-out version: line in config.yml (the ios example) never matches
var (
	configRg = regexp.MustCompile(`^(\s*version:\s*")[0-9]+\.[0-9]+\.[0-9]+(".*)$`)
	packRg   = regexp.MustCompile(`^(\s*"version":\s*")[0-9]+\.[0-9]+\.[0-9]+(".*)$`)
)

// replaceVersion replaces only the first matching line
func replaceVersion(path string, rg *regexp.Regexp, v ver) ([]byte, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	lines := strings.SplitAfter(string(data), "\n")
	for i, line := range lines {
		body := strings.TrimRight(line, "\r\n")
		if !rg.MatchString(body) {
			continue
		}
		lines[i] = rg.ReplaceAllString(body, "${1}"+v.String()+"${2}") + line[len(body):]
		return []byte(strings.Join(lines, "")), nil
	}
	return nil, fmt.Errorf("no version line: %s", path)
}

// writeLockVersion rewrites the versions in package-lock.json (the top "version" and packages[""] "version")
func writeLockVersion(path string, v ver) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	lines := strings.SplitAfter(string(data), "\n")
	top := regexp.MustCompile(`^(  "version":\s*")[^"]*(".*)$`)
	root := regexp.MustCompile(`^(      "version":\s*")[^"]*(".*)$`)
	doneTop, inRoot, doneRoot := false, false, false
	for i, line := range lines {
		body := strings.TrimRight(line, "\r\n")
		eol := line[len(body):]
		switch {
		case !doneTop && top.MatchString(body):
			lines[i] = top.ReplaceAllString(body, "${1}"+v.String()+"${2}") + eol
			doneTop = true
		case strings.TrimSpace(body) == `"": {`:
			inRoot = true
		case inRoot && !doneRoot && root.MatchString(body):
			lines[i] = root.ReplaceAllString(body, "${1}"+v.String()+"${2}") + eol
			doneRoot = true
		case inRoot && strings.HasPrefix(body, "    }"):
			inRoot = false
		}
	}
	if !doneTop || !doneRoot {
		return fmt.Errorf("no version line: %s", path)
	}
	return os.WriteFile(path, []byte(strings.Join(lines, "")), 0644)
}

// ---------------------------------------------------------------------------
// local.env

// loadLocalEnv reads _cmd/local.env, falling back to the main checkout's (the worktree's origin)
func loadLocalEnv() (map[string]string, string) {
	env := map[string]string{}
	paths := []string{filepath.Join("_cmd", "local.env")}
	if out, err := exec.Command("git", "rev-parse", "--path-format=absolute", "--git-common-dir").Output(); err == nil {
		main := filepath.Dir(strings.TrimSpace(string(out)))
		paths = append(paths, filepath.Join(main, "_cmd", "local.env"))
	}
	for _, p := range paths {
		f, err := os.Open(p)
		if err != nil {
			continue
		}
		defer f.Close()
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			k, val, ok := strings.Cut(line, "=")
			if !ok {
				continue
			}
			env[strings.TrimSpace(k)] = strings.Trim(strings.TrimSpace(val), `"'`)
		}
		return env, p
	}
	return env, ""
}

// ---------------------------------------------------------------------------
// helpers

// checkNotWorktree stops in a git worktree (a working tree other than the main one).
// In a worktree, git-dir (.git/worktrees/<name>) and git-common-dir (.git) differ
func checkNotWorktree() error {
	if worktreeBuild {
		return nil
	}
	path := func(flag string) (string, error) {
		out, err := exec.Command("git", "rev-parse", "--path-format=absolute", flag).Output()
		if err != nil {
			return "", fmt.Errorf("git rev-parse %s: %w", flag, err)
		}
		return filepath.Clean(strings.TrimSpace(string(out))), nil
	}
	gitDir, err := path("--git-dir")
	if err != nil {
		return err
	}
	commonDir, err := path("--git-common-dir")
	if err != nil {
		return err
	}
	if !strings.EqualFold(gitDir, commonDir) {
		return errors.New("not run in a worktree (wails3 build and npm break the node_modules junction). Run it in the main checkout (or set worktreeBuild to true in build.go)")
	}
	return nil
}

func selectApps(only string) ([]App, error) {
	if only == "" {
		return apps, nil
	}
	var names []string
	for _, a := range apps {
		if a.Name == only {
			return []App{a}, nil
		}
		names = append(names, a.Name)
	}
	return nil, fmt.Errorf("-only %s: no such app (%s)", only, strings.Join(names, " / "))
}

// run runs a command and streams its output. An empty dir means the root
func run(dir, name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	fmt.Println(">", name, strings.Join(args, " "))
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s %s: %w", name, strings.Join(args, " "), err)
	}
	return nil
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// existingBuildInfoFiles are the build-info files of all apps that exist (relative to the root)
func existingBuildInfoFiles() []string {
	files := []string{versionFile} // kicho: アプリの外にあるので、buildInfoFiles では拾えない
	for _, a := range apps {
		for _, f := range buildInfoFiles {
			p := filepath.ToSlash(filepath.Join(a.Dir, f))
			if fileExists(p) {
				files = append(files, p)
			}
		}
	}
	return files
}

// changedFiles are the files with uncommitted changes
func changedFiles(files []string) []string {
	if len(files) == 0 {
		return nil
	}
	out, err := exec.Command("git", append([]string{"diff", "--name-only", "HEAD", "--"}, files...)...).Output()
	if err != nil {
		return nil
	}
	var changed []string
	for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if l != "" {
			changed = append(changed, l)
		}
	}
	return changed
}

// dirtySet are the tracked files under dir with uncommitted changes (relative to the root)
func dirtySet(dir string) map[string]bool {
	set := map[string]bool{}
	out, err := exec.Command("git", "diff", "--name-only", "HEAD", "--", filepath.ToSlash(dir)).Output()
	if err != nil {
		return set
	}
	for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if l != "" {
			set[l] = true
		}
	}
	return set
}

// copyDir copies the contents of src over dst
func copyDir(src, dst string) error {
	if _, err := os.Stat(src); err != nil {
		return fmt.Errorf("%s does not exist (the build produced nothing)", src)
	}
	var files []string
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			files = append(files, p)
		}
		return nil
	})
	if err != nil {
		return err
	}
	sort.Strings(files)
	for _, p := range files {
		rel, _ := filepath.Rel(src, p)
		to := filepath.Join(dst, rel)
		if err := os.MkdirAll(filepath.Dir(to), 0755); err != nil {
			return err
		}
		if err := copyFile(p, to); err != nil {
			return err
		}
	}
	return nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, info.Mode().Perm())
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}
