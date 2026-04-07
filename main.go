package main

import (
	"bytes"
	"fmt"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

func main() {
	log.SetFlags(0)
	log.SetPrefix("sx: ")

	cwd, err := os.Getwd()
	if err != nil {
		log.Fatalf("getwd: %v", err)
	}

	cacheRoot := cacheDir()
	sessionID := fmt.Sprintf("%d", time.Now().UnixNano())
	appID := "dev.sx.session" + sessionID
	buildDir := filepath.Join(cacheRoot, "build", sessionID)
	repoDir := filepath.Join(cacheRoot, "repo")
	remoteName := "sx-local"

	shellCmd := filepath.Base(os.Getenv("SHELL"))
	if shellCmd == "" || shellCmd == "." {
		shellCmd = "bash"
	}

	if err := os.MkdirAll(filepath.Dir(buildDir), 0o755); err != nil {
		log.Fatalf("mkdir build parent: %v", err)
	}
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		log.Fatalf("mkdir repo: %v", err)
	}

	// 2. nix build
	out, err := captureStdout("nix", "build", "--print-out-paths", "--no-link", "path:.#default")
	if err != nil {
		log.Fatalf("nix build: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	nixEnv := lines[len(lines)-1]
	log.Printf("nix env: %s", nixEnv)

	// 3. flatpak build-init
	run("flatpak", "build-init", buildDir, appID,
		"org.freedesktop.Sdk", "org.freedesktop.Platform", "25.08")

	// 4. populate <buildDir>/files with a recursive copy of the nix env.
	// cp -aR preserves symlinks-as-symlinks, so directories stay as real
	// directories (flatpak build-finish can walk them) and leaf files that
	// point into /nix/store are preserved, resolving at runtime through the
	// /nix/store:ro mount.
	filesDir := filepath.Join(buildDir, "files")
	if err := os.MkdirAll(filesDir, 0o755); err != nil {
		log.Fatalf("mkdir files: %v", err)
	}
	run("cp", "-aR", nixEnv+"/.", filesDir+"/")
	// nix store paths are read-only (dr-xr-xr-x); make the copy writable so
	// build-finish can modify it and so cleanup can remove it later.
	run("chmod", "-R", "u+w", filesDir)

	// flatpak build-finish opens share/{applications,icons} with O_NOFOLLOW,
	// which fails when buildEnv has made them symlinks (happens when only one
	// package provides that subdir). We don't need desktop integration here,
	// so just drop them.
	for _, p := range []string{"share/applications", "share/icons"} {
		_ = os.RemoveAll(filepath.Join(filesDir, p))
	}

	// 5. flatpak build-finish
	run("flatpak", "build-finish", buildDir,
		"--command="+shellCmd,
		"--share=network",
		"--socket=wayland",
		"--device=dri",
		"--filesystem=/nix/store:ro",
	)

	// 6. flatpak build-export
	run("flatpak", "build-export", repoDir, buildDir)

	// 7. install (user scope, from local repo)
	run("flatpak", "--user", "remote-add", "--if-not-exists",
		"--no-gpg-verify", remoteName, repoDir)
	run("flatpak", "--user", "install", "-y", "--noninteractive",
		remoteName, appID)

	// 8. cleanup on exit / signal
	cleanedUp := false
	cleanup := func() {
		if cleanedUp {
			return
		}
		cleanedUp = true
		log.Printf("cleaning up %s", appID)
		_ = exec.Command("flatpak", "--user", "uninstall",
			"-y", "--noninteractive", appID).Run()
		_ = os.RemoveAll(buildDir)
	}
	defer cleanup()

	// Swallow SIGINT so the user can Ctrl-C things *inside* the shell
	// without killing sx. The child process gets its own SIGINT from the tty.
	sigintCh := make(chan os.Signal, 1)
	signal.Notify(sigintCh, syscall.SIGINT)
	go func() {
		for range sigintCh {
		}
	}()

	// SIGTERM still triggers an orderly shutdown.
	sigtermCh := make(chan os.Signal, 1)
	signal.Notify(sigtermCh, syscall.SIGTERM)
	go func() {
		<-sigtermCh
		cleanup()
		os.Exit(143)
	}()

	// 9. run the shell
	log.Printf("launching shell (%s) in sandbox", shellCmd)
	cmd := exec.Command("flatpak", "run",
		"--filesystem="+cwd,
		"--filesystem=/nix/store:ro",
		"--share=network",
		"--socket=wayland",
		"--device=dri",
		"--cwd="+cwd,
		"--command="+shellCmd,
		appID,
	)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		log.Printf("shell exited: %v", err)
	}
}

func cacheDir() string {
	if x := os.Getenv("XDG_CACHE_HOME"); x != "" {
		return filepath.Join(x, "sx")
	}
	h, err := os.UserHomeDir()
	if err != nil {
		log.Fatalf("home dir: %v", err)
	}
	return filepath.Join(h, ".cache", "sx")
}

func run(name string, args ...string) {
	log.Printf("$ %s %s", name, strings.Join(args, " "))
	cmd := exec.Command(name, args...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		log.Fatalf("%s failed: %v", name, err)
	}
}

func captureStdout(name string, args ...string) (string, error) {
	log.Printf("$ %s %s", name, strings.Join(args, " "))
	cmd := exec.Command(name, args...)
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return "", err
	}
	return buf.String(), nil
}
