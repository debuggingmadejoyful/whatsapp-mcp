package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"

	"github.com/Bert-Oja/whatsapp-mcp/internal/auth"
	"github.com/Bert-Oja/whatsapp-mcp/internal/tenant"
)

const tenantUsage = `usage: whatsapp-mcp tenant <command> [flags]

  add <name> [-adopt]   create a tenant and print its access key; -adopt moves the
                        single-user session and messages in the store root into it
  list                  list tenants
  accounts <name>       list the WhatsApp accounts a tenant has added
  remove-account <name> <label>
                        unlink one WhatsApp account and delete its data
  add-token <name> [-value <token>]
                        issue a long-lived API bearer token for clients that cannot
                        do OAuth, or import an existing one with -value
  rotate-key <name>     issue a new access key and revoke every token, API tokens included
  disable <name>        refuse sign-in and disconnect WhatsApp, keeping the data
  enable <name>         allow sign-in again
  remove <name>         unlink the WhatsApp device and delete the tenant's data

The store directory comes from -store-dir or STORE_DIR.
`

func tenantCommand(args []string) int {
	if len(args) == 0 {
		fmt.Fprint(os.Stderr, tenantUsage)
		return 2
	}
	fs := flag.NewFlagSet("tenant "+args[0], flag.ContinueOnError)
	storeDir := fs.String("store-dir", envOr("STORE_DIR", "store"), "store directory")
	adopt := fs.Bool("adopt", false, "move the single-user data in the store root into the new tenant")
	value := fs.String("value", "", "existing token to import with add-token")
	if err := fs.Parse(reorderFlags(args[1:])); err != nil {
		return 2
	}

	store, err := auth.OpenStore(*storeDir)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer store.Close()

	name := strings.TrimSpace(fs.Arg(0))
	needName := args[0] != "list"
	if needName && name == "" {
		fmt.Fprint(os.Stderr, tenantUsage)
		return 2
	}

	switch args[0] {
	case "add":
		t, key, err := store.AddTenant(name)
		if err != nil {
			return fail(err)
		}
		if *adopt {
			moved, err := adoptRoot(*storeDir, tenant.Dir(*storeDir, t.ID))
			if err != nil {
				_ = store.DeleteTenant(t.ID)
				return fail(fmt.Errorf("adopt existing data: %w", err))
			}
			fmt.Printf("Moved %d entries into tenant %s. The server files them under the account %q on its next pass.\n", moved, t.Name, tenant.MigratedLabel)
		}
		fmt.Printf("Tenant:     %s (%s)\nAccess key: %s\n", t.Name, t.ID, key)
		fmt.Println("The key is shown once. Give it to the user over a private channel.")
	case "list":
		tenants, err := store.Tenants()
		if err != nil {
			return fail(err)
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "NAME\tID\tSTATUS\tACCOUNTS\tSESSIONS\tCREATED")
		for _, t := range tenants {
			accounts, err := store.Accounts(t.ID)
			if err != nil {
				return fail(err)
			}
			sessions := 0
			for _, a := range accounts {
				if tenant.HasSession(tenant.AccountDir(*storeDir, t.ID, a.ID)) {
					sessions++
				}
			}
			pending := ""
			if tenant.HasSession(tenant.Dir(*storeDir, t.ID)) {
				pending = " (+1 awaiting migration)"
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%d\t%d%s\t%s\n", t.Name, t.ID, t.Status, len(accounts), sessions, pending, t.CreatedAt.Format("2006-01-02"))
		}
		tw.Flush()
	case "accounts":
		t, err := store.TenantByName(name)
		if err != nil {
			return fail(err)
		}
		accounts, err := store.Accounts(t.ID)
		if err != nil {
			return fail(err)
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "LABEL\tID\tSESSION\tCREATED")
		for _, a := range accounts {
			session := "no"
			if tenant.HasSession(tenant.AccountDir(*storeDir, t.ID, a.ID)) {
				session = "yes"
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", a.Label, a.ID, session, a.CreatedAt.Format("2006-01-02"))
		}
		tw.Flush()
	case "remove-account":
		t, err := store.TenantByName(name)
		if err != nil {
			return fail(err)
		}
		label := auth.NormalizeLabel(fs.Arg(1))
		accounts, err := store.Accounts(t.ID)
		if err != nil {
			return fail(err)
		}
		for _, a := range accounts {
			if a.Label != label {
				continue
			}
			if err := store.MarkAccountRemoved(t.ID, a.ID); err != nil {
				return fail(err)
			}
			fmt.Printf("%s/%s marked for removal. The server unlinks the device and deletes its data within 30 seconds.\n", name, label)
			return 0
		}
		fmt.Fprintf(os.Stderr, "%s has no account %q\n", name, label)
		return 1
	case "add-token":
		token, err := store.AddAPIToken(name, strings.TrimSpace(*value))
		if err != nil {
			return fail(err)
		}
		if *value != "" {
			fmt.Printf("Imported the token for %s.\n", name)
		} else {
			fmt.Printf("API token: %s\nSend it as Authorization: Bearer <token>. It is shown once.\n", token)
		}
	case "rotate-key":
		key, err := store.RotateKey(name)
		if err != nil {
			return fail(err)
		}
		fmt.Printf("Access key: %s\nEvery client signed in as %s has been signed out.\n", key, name)
	case "disable":
		if err := store.SetStatus(name, auth.StatusDisabled); err != nil {
			return fail(err)
		}
		fmt.Printf("%s disabled. The server disconnects its WhatsApp within 30 seconds.\n", name)
	case "enable":
		if err := store.SetStatus(name, auth.StatusActive); err != nil {
			return fail(err)
		}
		fmt.Printf("%s enabled.\n", name)
	case "remove":
		if err := store.SetStatus(name, auth.StatusRemoved); err != nil {
			return fail(err)
		}
		fmt.Printf("%s marked for removal. The server unlinks the device and deletes its data within 30 seconds.\n", name)
	default:
		fmt.Fprint(os.Stderr, tenantUsage)
		return 2
	}
	return 0
}

func reorderFlags(args []string) []string {
	var flags, rest []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if strings.HasPrefix(a, "-") {
			flags = append(flags, a)
			if flagName := strings.TrimLeft(a, "-"); (flagName == "store-dir" || flagName == "value") && i+1 < len(args) {
				i++
				flags = append(flags, args[i])
			}
		} else {
			rest = append(rest, a)
		}
	}
	return append(flags, rest...)
}

func fail(err error) int {
	if errors.Is(err, auth.ErrNotFound) {
		fmt.Fprintln(os.Stderr, "no such tenant")
	} else {
		fmt.Fprintln(os.Stderr, err)
	}
	return 1
}

func adoptRoot(root, dest string) (int, error) {
	if _, err := os.Stat(filepath.Join(root, "whatsapp.db")); err != nil {
		return 0, errors.New("no whatsapp.db in the store root")
	}
	if err := os.MkdirAll(dest, 0o700); err != nil {
		return 0, err
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return 0, err
	}
	moved := 0
	for _, e := range entries {
		name := e.Name()
		if !adoptable(name, e.IsDir()) {
			continue
		}
		if err := os.Rename(filepath.Join(root, name), filepath.Join(dest, name)); err != nil {
			return moved, err
		}
		moved++
	}
	return moved, nil
}

func adoptable(name string, isDir bool) bool {
	if isDir {
		return name != "tenants" && name != "lost+found"
	}
	return strings.HasPrefix(name, "whatsapp.db") || strings.HasPrefix(name, "messages.db")
}
