package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/flymuxdotdev/suno2api-go/internal/conf"

	"golang.org/x/term"
)

// createSuperuser makes an active, verified account with the superadmin
// role. Values come from SUPERUSER_EMAIL / SUPERUSER_PASSWORD /
// SUPERUSER_NAME, or from prompts (the password without echo).
// With -if-no-users, it exits cleanly when users already exist or when
// neither SUPERUSER_EMAIL nor SUPERUSER_PASSWORD is set.
func createSuperuser(cd *conf.Data, args []string) error {
	fs := flag.NewFlagSet("create-superuser", flag.ContinueOnError)
	ifNoUsers := fs.Bool("if-no-users", false, "create only when the database has no users yet (no-op otherwise)")
	if err := fs.Parse(args); err != nil {
		return err
	}

	email := strings.TrimSpace(os.Getenv("SUPERUSER_EMAIL"))
	password := os.Getenv("SUPERUSER_PASSWORD")
	if *ifNoUsers {
		if email == "" && password == "" {
			fmt.Fprintln(os.Stderr, "SUPERUSER_EMAIL and SUPERUSER_PASSWORD not set; skipping automatic super administrator bootstrap")
			return nil
		}
		if email == "" || password == "" {
			return errors.New("both SUPERUSER_EMAIL and SUPERUSER_PASSWORD must be set with -if-no-users")
		}
	}

	in := bufio.NewReader(os.Stdin)
	if email == "" {
		fmt.Fprint(os.Stderr, "Email: ")
		line, err := in.ReadString('\n')
		if err != nil && line == "" {
			return err
		}
		email = strings.TrimSpace(line)
	}
	if password == "" {
		if !term.IsTerminal(int(os.Stdin.Fd())) {
			return errors.New("set SUPERUSER_PASSWORD when stdin is not a terminal")
		}
		first, err := readSecret("Password: ")
		if err != nil {
			return err
		}
		again, err := readSecret("Password (again): ")
		if err != nil {
			return err
		}
		if first != again {
			return errors.New("passwords do not match")
		}
		password = first
	}
	email = strings.ToLower(strings.TrimSpace(email))
	if !strings.Contains(email, "@") {
		return errors.New("not a valid email address")
	}
	if n := len([]rune(password)); n < 8 || n > 128 {
		return errors.New("password must be 8 to 128 characters")
	}

	users, cleanup, err := buildUsers(cd)
	if err != nil {
		return err
	}
	defer cleanup()
	if *ifNoUsers {
		u, created, err := users.CreateSuperuserIfNoUsers(context.Background(), email, password, os.Getenv("SUPERUSER_NAME"))
		if err != nil {
			return err
		}
		if !created {
			fmt.Fprintln(os.Stderr, "users already exist; skipping create-superuser")
			return nil
		}
		fmt.Fprintf(os.Stderr, "created super administrator %s (%s)\n", u.Email, u.ID)
		return nil
	}
	u, err := users.CreateSuperuser(context.Background(), email, password, os.Getenv("SUPERUSER_NAME"))
	if err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "created super administrator %s (%s)\n", u.Email, u.ID)
	return nil
}

func readSecret(prompt string) (string, error) {
	fmt.Fprint(os.Stderr, prompt)
	b, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Fprintln(os.Stderr)
	return string(b), err
}
