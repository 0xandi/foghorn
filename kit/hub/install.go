package hub

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

// Where Install puts things.
const (
	BinDir  = "/opt/foghorn"
	DataDir = "/var/lib/foghorn"
	account = "foghorn"
	service = "foghorn"
	unit    = "/etc/systemd/system/foghorn.service"
)

const unitText = `[Unit]
Description=Foghorn
After=network-online.target
Wants=network-online.target

[Service]
User=foghorn
ExecStart=/opt/foghorn/foghorn-hub serve --data /var/lib/foghorn
# NAME=value lines for the ${VAR} tokens in the config files
EnvironmentFile=-/var/lib/foghorn/env
Restart=on-failure
RestartSec=10
UMask=0077
NoNewPrivileges=yes
PrivateTmp=yes
PrivateDevices=yes
ProtectSystem=strict
ProtectHome=yes
ProtectKernelTunables=yes
ProtectControlGroups=yes
RestrictSUIDSGID=yes
CapabilityBoundingSet=
ReadWritePaths=/var/lib/foghorn

[Install]
WantedBy=multi-user.target
`

// Install sets the hub and the given products up as one systemd service,
// or upgrades them: it copies the programs to BinDir, keeps the data in
// DataDir, and before an upgrade copies the old programs and data to
// DataDir/previous.
func Install(out io.Writer, self string, products []Product) error {
	if runtime.GOOS != "linux" {
		return errors.New("install works on Linux with systemd: elsewhere run foghorn-hub serve")
	}
	if os.Geteuid() != 0 {
		return errors.New("install needs root: run it with sudo")
	}
	installed, err := Find(BinDir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if len(products)+len(installed) == 0 {
		return errors.New("no product found: put a program such as foghorn-security next to foghorn-hub, or name its file")
	}
	run := func(name string, args ...string) error {
		b, err := exec.Command(name, args...).CombinedOutput()
		if err != nil {
			return fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, strings.TrimSpace(string(b)))
		}
		return nil
	}
	if _, err := user.Lookup(account); err != nil {
		if err := run("useradd", "--system", "--home-dir", DataDir, "--no-create-home", "--shell", "/usr/sbin/nologin", account); err != nil {
			return err
		}
	}
	upgrade := false
	if _, err := os.Stat(unit); err == nil {
		upgrade = true
		if err := run("systemctl", "stop", service); err != nil {
			return err
		}
	}
	for dir, mode := range map[string]os.FileMode{BinDir: 0o755, DataDir: 0o700} {
		if err := os.MkdirAll(dir, mode); err != nil {
			return err
		}
		if err := os.Chmod(dir, mode); err != nil {
			return err
		}
	}
	if upgrade {
		if err := keepPrevious(); err != nil {
			return fmt.Errorf("copy the old version: %w", err)
		}
		fmt.Fprintf(out, "Copied the old programs and data to %s.\n", filepath.Join(DataDir, "previous"))
	}
	files := []string{self}
	for _, p := range products {
		files = append(files, p.Bin)
	}
	for _, from := range files {
		to := filepath.Join(BinDir, filepath.Base(from))
		if from == to {
			continue
		}
		if err := copyFile(from, to, 0o755); err != nil {
			return err
		}
		fmt.Fprintf(out, "Installed %s.\n", to)
	}
	link := "/usr/local/bin/foghorn-hub"
	if _, err := os.Lstat(link); errors.Is(err, os.ErrNotExist) {
		if err := os.Symlink(filepath.Join(BinDir, "foghorn-hub"), link); err != nil {
			return err
		}
	}
	if err := Own(DataDir); err != nil {
		return err
	}
	if err := os.WriteFile(unit, []byte(unitText), 0o644); err != nil {
		return err
	}
	if err := run("systemctl", "daemon-reload"); err != nil {
		return err
	}
	return run("systemctl", "enable", "--now", service)
}

// Own gives everything in dir to the service's account, if there is one.
func Own(dir string) error {
	u, err := user.Lookup(account)
	if err != nil || os.Geteuid() != 0 {
		return nil
	}
	uid, err1 := strconv.Atoi(u.Uid)
	gid, err2 := strconv.Atoi(u.Gid)
	if err := errors.Join(err1, err2); err != nil {
		return err
	}
	return filepath.WalkDir(dir, func(name string, _ os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		return os.Lchown(name, uid, gid)
	})
}

// keepPrevious copies the programs and the data, without an older copy.
func keepPrevious() error {
	to := filepath.Join(DataDir, "previous")
	if err := os.RemoveAll(to); err != nil {
		return err
	}
	entries, err := os.ReadDir(DataDir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue // the password and env stay as they are
		}
		if err := os.CopyFS(filepath.Join(to, "data", e.Name()), os.DirFS(filepath.Join(DataDir, e.Name()))); err != nil {
			return err
		}
	}
	return os.CopyFS(filepath.Join(to, "programs"), os.DirFS(BinDir))
}

// copyFile replaces to in one step, so a running program is not written over.
func copyFile(from, to string, mode os.FileMode) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to+".new", os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if err := errors.Join(err, out.Chmod(mode), out.Close()); err != nil {
		return err
	}
	return os.Rename(to+".new", to)
}
