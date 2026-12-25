package main

import (
	"fmt"
	"strconv"

	"TDrive/backend/accounts"
	"TDrive/backend/processlock"
)

// Account mutations intentionally require the backend to be stopped. The GUI
// performs live account swaps inside its own process; the daemon owns the CLI
// backend and has no second concurrent engine to swap underneath it. Taking
// the ordinary process lock here also makes first-run migration safe.
func withAccountBackendLock(fn func() error) error {
	lock, err := processlock.Acquire("cli-account")
	if err != nil {
		return fmt.Errorf("stop the TDrive app or daemon before changing accounts: %w", err)
	}
	defer lock.Release()
	if _, err := accounts.Initialize(); err != nil {
		return err
	}
	return fn()
}

func runAccount(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("missing account command\n\nRun: tdrive account list|add|use <user-id>|remove <user-id>")
	}
	switch args[0] {
	case "list", "ls":
		if len(args) != 1 {
			return fmt.Errorf("usage: tdrive account list")
		}
		return printAccounts()
	case "add":
		if len(args) != 1 {
			return fmt.Errorf("usage: tdrive account add")
		}
		return addCLIAccount()
	case "use", "switch":
		if len(args) != 2 {
			return fmt.Errorf("usage: tdrive account use <user-id>")
		}
		return useCLIAccount(args[1])
	case "remove", "rm":
		if len(args) != 2 {
			return fmt.Errorf("usage: tdrive account remove <user-id>")
		}
		return removeCLIAccount(args[1])
	default:
		return fmt.Errorf("unknown account command %q", args[0])
	}
}

func printAccounts() error {
	return withAccountBackendLock(func() error {
		infos, err := accounts.List()
		if err != nil {
			return err
		}
		if len(infos) == 0 {
			fmt.Println("no accounts")
			return nil
		}
		for _, account := range infos {
			name := account.DisplayName
			if name == "" {
				name = "Telegram account"
			}
			active := " "
			if account.Active {
				active = "*"
			}
			username := ""
			if account.Username != "" {
				username = " @" + terminalSafeText(account.Username)
			}
			session := "not logged in"
			if account.HasSession {
				session = "logged in"
			}
			fmt.Printf("%s %d  %s%s  %s\n", active, account.UserID, terminalSafeText(name), username, session)
		}
		return nil
	})
}

func addCLIAccount() error {
	return withAccountBackendLock(func() error {
		account, err := accounts.CreateAndActivate()
		if err != nil {
			return err
		}
		fmt.Printf("active account slot: %s\n", terminalSafeText(account.Slot))
		fmt.Println("run `tdrive login` to sign in")
		return nil
	})
}

func useCLIAccount(value string) error {
	userID, err := strconv.ParseInt(value, 10, 64)
	if err != nil || userID <= 0 {
		return fmt.Errorf("usage: tdrive account use <user-id>")
	}
	return withAccountBackendLock(func() error {
		if err := accounts.ActivateUser(userID); err != nil {
			return err
		}
		fmt.Printf("active account: %d\n", userID)
		return nil
	})
}

func removeCLIAccount(value string) error {
	userID, err := strconv.ParseInt(value, 10, 64)
	if err != nil || userID <= 0 {
		return fmt.Errorf("usage: tdrive account remove <user-id>")
	}
	if err := requireNonInteractiveConfirmation(cliCurrentOptions(), "account removal"); err != nil {
		return err
	}
	return withAccountBackendLock(func() error {
		if err := accounts.RemoveUser(userID); err != nil {
			return err
		}
		fmt.Printf("removed account: %d\n", userID)
		return nil
	})
}
