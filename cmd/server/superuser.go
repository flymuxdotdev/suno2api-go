package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/aapeli/suno2api-go/internal/conf"

	"golang.org/x/term"
)

// createSuperuser makes an active, verified account with the superadmin
// role. Values come from SUPERUSER_EMAIL / SUPERUSER_PASSWORD /
// SUPERUSER_NAME, or from prompts (the password without echo).
func createSuperuser(cd *conf.Data, ca *conf.Auth) error {
	in := bufio.NewReader(os.Stdin)
	email := os.Getenv("SUPERUSER_EMAIL")
	if email == "" {
		fmt.Fprint(os.Stderr, "Email: ")
		line, err := in.ReadString('\n')
		if err != nil && line == "" {
			return err
		}
		email = strings.TrimSpace(line)
	}
	password := os.Getenv("SUPERUSER_PASSWORD")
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

	users, cleanup, err := buildUsers(cd, ca)
	if err != nil {
		return err
	}
	defer cleanup()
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
