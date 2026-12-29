// Command pipanda is a self-hosted dashboard for Bambu Lab printers.
package main

import (
	"bufio"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"ganigeorgiev.com/pocketbase/pocketbase/cmd"
	"github.com/spf13/cobra"
	"golang.org/x/term"

	"git.hellish.dev/adg/pipanda-dashboard/internal/app"
)

// version is set at build time.
var version = "dev"

const (
	serviceStateDir = "/var/lib/pipanda"
	updateScript    = "/usr/local/bin/pipanda-update"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "pipanda:", err)
		os.Exit(1)
	}
}

func run() error {
	stateDir, err := findStateDir()
	if err != nil {
		return err
	}
	config := app.Config{StateDir: stateDir}
	if camera := env("PIPANDA_CAMERA_UPSTREAM", "http://127.0.0.1:1984"); camera != "off" {
		if config.Camera, err = url.Parse(camera); err != nil || config.Camera.Host == "" {
			return errors.New("PIPANDA_CAMERA_UPSTREAM is not a URL")
		}
	}
	a := app.New(config)
	a.RootCmd.Use = "pipanda"
	a.RootCmd.Short = "Dashboard for Bambu Lab printers"
	a.RootCmd.Version = version
	a.RootCmd.AddCommand(serveCommand(a), setupCommand(a), watchCommand(a), updateCommand(), cmd.NewSuperuserCommand(a))

	// Updating replaces this process and must work with a damaged database.
	if len(os.Args) > 1 && os.Args[1] == "update" {
		return update(os.Args[2:])
	}
	if err := dropPrivileges(stateDir); err != nil {
		return err
	}
	return a.Execute()
}

func env(name, fallback string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return fallback
}

func findStateDir() (string, error) {
	if dir := os.Getenv("PIPANDA_STATE_DIR"); dir != "" {
		return filepath.Abs(dir)
	}
	// `sudo pipanda setup` has to reach the service's own data.
	if os.Geteuid() == 0 {
		return serviceStateDir, nil
	}
	if dir := os.Getenv("XDG_STATE_HOME"); dir != "" {
		return filepath.Join(dir, "pipanda"), nil
	}
	home, err := os.UserHomeDir()
	return filepath.Join(home, ".local", "state", "pipanda"), err
}

// dropPrivileges switches from root to the owner of the state directory, so
// that no command leaves files behind that the service cannot open.
func dropPrivileges(dir string) error {
	if os.Geteuid() != 0 {
		return nil
	}
	info, err := os.Stat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	owner, ok := info.Sys().(*syscall.Stat_t)
	if !ok || owner.Uid == 0 {
		return nil
	}
	return errors.Join(
		syscall.Setgroups([]int{int(owner.Gid)}),
		syscall.Setgid(int(owner.Gid)),
		syscall.Setuid(int(owner.Uid)),
	)
}

func serveCommand(a *app.App) *cobra.Command {
	var address string
	command := &cobra.Command{
		Use:          "serve",
		Short:        "Run the dashboard",
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE: func(*cobra.Command, []string) error {
			fmt.Printf("pipanda %s is listening on %s\n", version, address)
			if err := a.Serve(address); !errors.Is(err, http.ErrServerClosed) {
				return err
			}
			return nil
		},
	}
	command.Flags().StringVar(&address, "http", env("PIPANDA_HTTP_ADDR", "127.0.0.1:8080"), "address to listen on (PIPANDA_HTTP_ADDR)")
	return command
}

func setupCommand(a *app.App) *cobra.Command {
	var email string
	var fromStdin bool
	command := &cobra.Command{
		Use:   "setup",
		Short: "Create an admin account, or reset its password",
		Long: "Create an admin account, or reset the password of an existing one.\n" +
			"The same sign-in works for the dashboard and for PocketBase at /_/.",
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE: func(*cobra.Command, []string) error {
			input := bufio.NewReader(os.Stdin)
			if email == "" {
				fmt.Print("Email: ")
				line, err := input.ReadString('\n')
				if err != nil {
					return err
				}
				email = strings.TrimSpace(line)
			}
			password, err := readPassword(input, fromStdin)
			if err != nil {
				return err
			}
			if err := a.Setup(email, password); err != nil {
				return err
			}
			fmt.Printf("%s can now sign in as an admin.\n", email)
			return nil
		},
	}
	command.Flags().StringVar(&email, "email", "", "email address of the admin")
	command.Flags().BoolVar(&fromStdin, "password-stdin", false, "read the password from standard input")
	return command
}

func readPassword(input *bufio.Reader, fromStdin bool) (string, error) {
	if fromStdin {
		line, err := input.ReadString('\n')
		if line = strings.TrimRight(line, "\r\n"); line == "" {
			return "", errors.Join(errors.New("no password on standard input"), err)
		}
		return line, nil
	}
	ask := func(prompt string) (string, error) {
		fmt.Print(prompt)
		defer fmt.Println()
		secret, err := term.ReadPassword(int(os.Stdin.Fd()))
		return string(secret), err
	}
	first, err := ask("Password (at least 8 characters): ")
	if err != nil {
		return "", err
	}
	second, err := ask("Repeat the password: ")
	if err != nil {
		return "", err
	}
	if first != second {
		return "", errors.New("the passwords do not match")
	}
	return first, nil
}

func updateCommand() *cobra.Command {
	// Only listed for help; run() handles it before the database opens.
	return &cobra.Command{
		Use: "update", Short: "Install the latest release (--check, --force)", DisableFlagParsing: true,
		RunE: func(_ *cobra.Command, args []string) error { return update(args) },
	}
}

func update(args []string) error {
	err := syscall.Exec(updateScript, append([]string{updateScript}, args...), os.Environ())
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%s is missing; reinstall from the latest release", updateScript)
	}
	return err
}
