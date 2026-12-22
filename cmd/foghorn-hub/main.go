// Command foghorn-hub is one login and one page for all Foghorn products on
// a machine. See kit/hub.
package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/0xandi/foghorn/kit/cli"
	"github.com/0xandi/foghorn/kit/hub"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() { cli.Main(root()) }

func root() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "foghorn-hub",
		Short: "One login and one page for all Foghorn products on this machine",
		Long: `Foghorn-hub finds the Foghorn products next to it (programs called
foghorn-<name>), runs them and shows them on one page behind one password,
each under its own path: /security.

On a Linux server, in the folder with the programs:
  sudo ./foghorn-hub install     sets everything up as one service, or upgrades it

To try it anywhere:
  ./foghorn-hub password --data ./data
  ./foghorn-hub serve --data ./data`,
		Version: version, SilenceUsage: true, SilenceErrors: true,
	}
	cmd.CompletionOptions.HiddenDefaultCmd = true
	cmd.AddCommand(serveCmd(), passwordCmd(), installCmd())
	return cmd
}

// here is this program's file, symlinks followed.
func here() (string, error) {
	self, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(self)
}

func serveCmd() *cobra.Command {
	var data, listen string
	cmd := &cobra.Command{
		Use:   "serve",
		Short: "Run the products and serve the page",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			self, err := here()
			if err != nil {
				return err
			}
			products, err := hub.Find(filepath.Dir(self))
			if err != nil {
				return err
			}
			if data, err = filepath.Abs(data); err != nil {
				return err
			}
			h := &hub.Hub{Products: products, Data: data, Listen: listen, Version: version, Log: slog.Default()}
			return h.Run(cmd.Context())
		},
	}
	cmd.Flags().StringVar(&data, "data", hub.DataDir, "`folder` with the password and a folder for each product")
	cmd.Flags().StringVar(&listen, "listen", "127.0.0.1:8480", "`address` of the page; put an HTTPS proxy in front")
	return cmd
}

func passwordCmd() *cobra.Command {
	var data string
	cmd := &cobra.Command{
		Use:   "password",
		Short: "Set the password of the page; everyone has to log in again",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := setPassword(cmd.OutOrStdout(), data); err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), "Password set.")
			return nil
		},
	}
	cmd.Flags().StringVar(&data, "data", hub.DataDir, "the `folder` that serve uses")
	return cmd
}

// setPassword asks twice on a terminal, or reads one line from a pipe.
func setPassword(out io.Writer, data string) error {
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		return store(data, strings.TrimRight(line, "\r\n"))
	}
	ask := func(text string) (string, error) {
		fmt.Fprint(out, text)
		b, err := term.ReadPassword(fd)
		fmt.Fprintln(out)
		return string(b), err
	}
	first, err := ask(fmt.Sprintf("New password (at least %d characters): ", hub.MinPassword))
	if err != nil {
		return err
	}
	again, err := ask("Once more: ")
	if err != nil {
		return err
	}
	if first != again {
		return errors.New("the two are different: nothing changed")
	}
	return store(data, first)
}

func store(data, password string) error {
	if err := hub.SetPassword(data, password); err != nil {
		return err
	}
	return hub.Own(data)
}

func installCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "install [program...]",
		Short: "Set the products up as one Linux service, or upgrade them",
		Long: `Install copies foghorn-hub and the products next to it, or the ones you
name, to ` + hub.BinDir + `, keeps their data in ` + hub.DataDir + ` and starts the
systemd service "foghorn" under an account of its own. Run it again with newer
programs to upgrade, or with another product to add it: the products already
there stay. An upgrade first copies the old programs and data to
` + hub.DataDir + `/previous.`,
		Example: "  sudo ./foghorn-hub install\n  sudo foghorn-hub install ./foghorn-security",
		RunE: func(cmd *cobra.Command, args []string) error {
			self, err := here()
			if err != nil {
				return err
			}
			products, err := hub.Find(filepath.Dir(self))
			if err != nil {
				return err
			}
			if len(args) > 0 {
				products = nil
				for _, file := range args {
					if file, err = filepath.Abs(file); err != nil {
						return err
					}
					found, err := hub.Find(filepath.Dir(file))
					if err != nil {
						return err
					}
					n := len(products)
					for _, p := range found {
						if p.Bin == file {
							products = append(products, p)
						}
					}
					if len(products) == n {
						return fmt.Errorf("%s is not a Foghorn product: want a program called foghorn-<name>", file)
					}
				}
			}
			out := cmd.OutOrStdout()
			if err := hub.Install(out, self, products); err != nil {
				return err
			}
			fmt.Fprintln(out, "Foghorn runs on http://127.0.0.1:8480/. Its log: journalctl -u foghorn")
			if _, err := os.Stat(filepath.Join(hub.DataDir, "password")); errors.Is(err, os.ErrNotExist) {
				if !term.IsTerminal(int(os.Stdin.Fd())) {
					fmt.Fprintln(out, "Next: sudo foghorn-hub password")
					return nil
				}
				if err := setPassword(out, hub.DataDir); err != nil {
					return fmt.Errorf("%w (Foghorn is installed: set the password with sudo foghorn-hub password)", err)
				}
				fmt.Fprintln(out, "Password set.")
			}
			return nil
		},
	}
}
