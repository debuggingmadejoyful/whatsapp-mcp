package tenant

import (
	"os"
	"path/filepath"
	"strings"
)

const (
	accountsDirName    = "accounts"
	MigratedLabel      = "main"
	sessionFilePrefix  = "whatsapp.db"
	messagesFilePrefix = "messages.db"
)

func Dir(root, tenantID string) string {
	return filepath.Join(root, "tenants", tenantID)
}

func AccountDir(root, tenantID, accountID string) string {
	return filepath.Join(Dir(root, tenantID), accountsDirName, accountID)
}

func HasSession(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, sessionFilePrefix))
	return err == nil
}

func accountData(name string, isDir bool, keepDirs []string) bool {
	if isDir {
		for _, keep := range keepDirs {
			if name == keep {
				return false
			}
		}
		return true
	}
	return strings.HasPrefix(name, sessionFilePrefix) || strings.HasPrefix(name, messagesFilePrefix)
}

func HoldsAccountData(dir string, keepDirs ...string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if accountData(e.Name(), e.IsDir(), keepDirs) {
			return true
		}
	}
	return false
}

func MoveAccountData(src, dest string, keepDirs ...string) (int, error) {
	if err := os.MkdirAll(dest, 0o700); err != nil {
		return 0, err
	}
	entries, err := os.ReadDir(src)
	if err != nil {
		return 0, err
	}
	moved := 0
	for _, e := range entries {
		name := e.Name()
		if !accountData(name, e.IsDir(), keepDirs) {
			continue
		}
		if err := os.Rename(filepath.Join(src, name), filepath.Join(dest, name)); err != nil {
			return moved, err
		}
		moved++
	}
	return moved, nil
}
