package claude

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

func desktopSandboxSettings(base string, enabled bool, writableRoots []string) (string, error) {
	raw, err := os.ReadFile(base)
	if err != nil {
		return "", err
	}
	var settings map[string]any
	if err := json.Unmarshal(raw, &settings); err != nil {
		return "", err
	}
	if settings == nil {
		return "", errors.New("desktop Claude settings must be an object")
	}
	sandbox, _ := settings["sandbox"].(map[string]any)
	if sandbox == nil {
		sandbox = make(map[string]any)
	}
	sandbox["enabled"] = enabled
	if enabled {
		sandbox["allowUnsandboxedCommands"] = false
		sandbox["failIfUnavailable"] = true
		sandbox["excludedCommands"] = []string{}
		filesystem, _ := sandbox["filesystem"].(map[string]any)
		if filesystem == nil {
			filesystem = make(map[string]any)
		}
		filesystem["allowWrite"] = append([]string{}, writableRoots...)
		filesystem["disabled"] = false
		sandbox["filesystem"] = filesystem
	}
	settings["sandbox"] = sandbox
	body, err := json.Marshal(settings)
	if err != nil {
		return "", err
	}
	hash := sha256.Sum256(body)
	name := filepath.Join(filepath.Dir(base), "desktop-settings-"+hex.EncodeToString(hash[:8])+".json")
	f, err := os.CreateTemp(filepath.Dir(base), ".desktop-settings-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(body)
	if err := errors.Join(err, f.Close()); err != nil {
		return "", err
	}
	if err := os.Rename(f.Name(), name); err != nil {
		return "", err
	}
	return name, nil
}
