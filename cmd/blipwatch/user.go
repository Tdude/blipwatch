package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"golang.org/x/term"

	"github.com/Tdude/blipwatch/internal/identity"
	"github.com/Tdude/blipwatch/internal/store"
)

const (
	defaultDB   = "data/blipwatch.db"
	defaultLink = "http://127.0.0.1:8377/"
	userUsage   = `usage: blipwatch user [--db FILE] COMMAND
  add NAME [--admin] [--password-file FILE]   make an account (asks for a password)
  passwd NAME [--password-file FILE]          give an account a new password
  invite                                      make an invite link: one friend, one week
  invites [--revoke-all]                      show the unused invites, or make them worthless
  list                                        show the accounts
  remove NAME                                 delete an account and what it saved`
)

// userTool is what the "user" command works with; tests give it their own.
type userTool struct {
	env         func(string) string
	out, errOut io.Writer
	askPassword func() (string, error)
	cost        int
	now         func() time.Time
	accounts    *identity.Accounts
}

// askAtTerminal asks for a password twice without showing it.
func askAtTerminal() (string, error) {
	fmt.Fprint(os.Stderr, "Password: ")
	first, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return "", fmt.Errorf("could not read a password here; use --password-file: %w", err)
	}
	fmt.Fprint(os.Stderr, "Again: ")
	second, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return "", fmt.Errorf("could not read a password here; use --password-file: %w", err)
	}
	if string(first) != string(second) {
		return "", errors.New("the two passwords differ")
	}
	return string(first), nil
}

func (u userTool) password(file string) (string, error) {
	if file == "" {
		return u.askPassword()
	}
	text, err := os.ReadFile(file)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(text)), nil
}

// parse reads a command's options wherever they stand among its arguments, and returns the rest.
func parse(flags *flag.FlagSet, args []string) ([]string, error) {
	flags.SetOutput(io.Discard)
	rest := []string{}
	for len(args) > 0 {
		if err := flags.Parse(args); err != nil {
			return nil, err
		}
		args = flags.Args()
		if len(args) > 0 {
			rest, args = append(rest, args[0]), args[1:]
		}
	}
	return rest, nil
}

// runUser is "blipwatch user …". It returns the exit code.
func runUser(args []string, tool userTool) int {
	top := flag.NewFlagSet("user", flag.ContinueOnError)
	top.SetOutput(io.Discard)
	db := top.String("db", "", "")
	if err := top.Parse(args); err != nil || top.NArg() == 0 {
		fmt.Fprintln(tool.errOut, userUsage)
		return 2
	}
	if *db == "" {
		if *db = tool.env("BLIPWATCH_DB"); *db == "" {
			*db = defaultDB
		}
	}
	commands := map[string]func(userTool, []string) error{"add": userAdd, "passwd": userPasswd, "invite": userInvite,
		"invites": userInvites, "list": userList, "remove": userRemove}
	command, known := commands[top.Arg(0)]
	if !known {
		fmt.Fprintln(tool.errOut, userUsage)
		return 2
	}
	database, err := store.Open(*db)
	if err != nil {
		fmt.Fprintln(tool.errOut, err)
		return 1
	}
	defer database.Close()
	if tool.accounts, err = identity.New(database, tool.cost); err != nil {
		fmt.Fprintln(tool.errOut, err)
		return 1
	}
	if err := command(tool, top.Args()[1:]); err != nil {
		fmt.Fprintln(tool.errOut, err)
		return 1
	}
	return 0
}

func oneName(rest []string) (string, error) {
	if len(rest) != 1 {
		return "", errors.New("give one name")
	}
	return rest[0], nil
}

func userAdd(u userTool, args []string) error {
	flags := flag.NewFlagSet("add", flag.ContinueOnError)
	admin := flags.Bool("admin", false, "")
	file := flags.String("password-file", "", "")
	rest, err := parse(flags, args)
	if err != nil {
		return err
	}
	given, err := oneName(rest)
	if err != nil {
		return err
	}
	name, err := identity.CheckedName(given) // before asking for a password: a bad name should cost nothing
	if err != nil {
		return err
	}
	password, err := u.password(*file)
	if err != nil {
		return err
	}
	if err := u.accounts.Add(name, password, *admin); err != nil {
		return err
	}
	role := ""
	if *admin {
		role = " (admin)"
	}
	fmt.Fprintf(u.out, "account %s made%s. The page now asks people to sign in before they change anything.\n", name, role)
	return nil
}

func userPasswd(u userTool, args []string) error {
	flags := flag.NewFlagSet("passwd", flag.ContinueOnError)
	file := flags.String("password-file", "", "")
	rest, err := parse(flags, args)
	if err != nil {
		return err
	}
	given, err := oneName(rest)
	if err != nil {
		return err
	}
	name, err := identity.CheckedName(given)
	if err != nil {
		return err
	}
	if known, err := u.accounts.Has(name); err != nil {
		return err
	} else if !known { // before asking: a wrong name should cost nothing
		return fmt.Errorf("no account called %s", name)
	}
	password, err := u.password(*file)
	if err != nil {
		return err
	}
	if _, err := u.accounts.SetPassword(name, password); err != nil {
		return err
	}
	fmt.Fprintf(u.out, "new password set for %s. Anyone signed in as %s has been signed out.\n", name, name)
	return nil
}

func userInvite(u userTool, _ []string) error {
	invite, err := u.accounts.Invite(seconds(u.now()), nil)
	if err != nil {
		return err
	}
	base := strings.TrimSpace(u.env("BLIPWATCH_PUBLIC_URL"))
	if base == "" {
		base = defaultLink
	}
	fmt.Fprintf(u.out, "%s#invite=%s\n", base, invite)
	fmt.Fprintln(u.errOut, "Send it to one person. It works once and runs out in a week.")
	return nil
}

func userInvites(u userTool, args []string) error {
	flags := flag.NewFlagSet("invites", flag.ContinueOnError)
	revoke := flags.Bool("revoke-all", false, "")
	if _, err := parse(flags, args); err != nil {
		return err
	}
	if *revoke {
		revoked, err := u.accounts.RevokeInvites()
		if err != nil {
			return err
		}
		fmt.Fprintf(u.out, "%d unused invite(s) revoked.\n", revoked)
		return nil
	}
	found, err := u.accounts.OpenInvites(seconds(u.now()))
	if err != nil {
		return err
	}
	if len(found) == 0 {
		fmt.Fprintln(u.out, "no unused invites")
	}
	for _, invite := range found {
		maker := invite.MadeBy
		if maker == "" {
			maker = "the command line"
		}
		runsOut := time.Unix(int64(invite.Expires), 0).Local().Format("2006-01-02 15:04")
		fmt.Fprintf(u.out, "runs out %s, made by %s\n", runsOut, maker)
	}
	return nil
}

func userList(u userTool, _ []string) error {
	people, err := u.accounts.People()
	if err != nil {
		return err
	}
	if len(people) == 0 {
		fmt.Fprintln(u.out, "no accounts: the page is open")
	}
	for _, person := range people {
		role := ""
		if person.Admin {
			role = " (admin)"
		}
		fmt.Fprintf(u.out, "%s%s\n", person.Name, role)
	}
	return nil
}

func userRemove(u userTool, args []string) error {
	given, err := oneName(args)
	if err != nil {
		return err
	}
	removed, err := u.accounts.Remove(identity.NormalName(given))
	if err != nil {
		return err
	}
	if !removed {
		return fmt.Errorf("no account called %s", given)
	}
	left, err := u.accounts.Count()
	if err != nil {
		return err
	}
	open := ""
	if left == 0 {
		open = " No accounts left: the page is open again."
	}
	fmt.Fprintf(u.out, "account %s removed.%s\n", given, open)
	return nil
}

func seconds(when time.Time) float64 {
	return float64(when.UnixMilli()) / 1000
}
