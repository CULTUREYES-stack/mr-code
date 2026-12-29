package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

type providerProfile struct {
	BaseURL, Model, Key           string
	ReviewModel, Protocol, Judges string            `json:",omitempty"`
	CoderModel                    string            `json:",omitempty"`
	Specialists                   map[string]string `json:",omitempty"`
	// Places are the team members chosen from another provider than Main's.
	Places map[string]backupModel `json:",omitempty"`
}

// keychainOn is off only in tests, which must never touch the owner's real
// credential store.
var keychainOn = true

// secretStore is replaced in tests, for the same reason.
var secretStore = keepSecret

func providerKeychain(stateDir string, profile *providerProfile) (providerProfile, error) {
	var value []byte
	if profile != nil {
		data, err := json.Marshal(profile)
		if err != nil {
			return providerProfile{}, err
		}
		value = data
	}
	raw, err := secretStore(stateDir, "Mr. Code provider", value)
	if err != nil {
		return providerProfile{}, err
	}
	var result providerProfile
	if json.Unmarshal(raw, &result) != nil {
		return providerProfile{}, errors.New("could not verify the credential store result")
	}
	return result, nil
}

// dropSecret takes dir's emptied entry out of the operating system's store. One
// that stays holds nothing.
func dropSecret(dir string) {
	if !keychainOn {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	switch account := filepath.Base(dir); runtime.GOOS {
	case "darwin":
		_ = exec.CommandContext(ctx, "/usr/bin/security", "delete-generic-password", "-s", secretService, "-a", account).Run()
	case "linux":
		_ = exec.CommandContext(ctx, "secret-tool", "clear", "service", secretService, "project", account).Run()
	}
}

// secretService names Mr. Code's entries in the operating system's store.
const secretService = "MrCode.Provider"

// keepSecret stores value in the operating system's credential store under
// dir's name, or reads it back when value is nil. dir holds only a marker
// (and on Windows the sealed value), never the secret in the clear.
func keepSecret(stateDir, label string, value []byte) ([]byte, error) {
	if !keychainOn {
		return nil, errors.New("the credential store is off")
	}
	marker := filepath.Join(stateDir, "remembered-provider")
	if value == nil {
		if _, err := os.Stat(marker); err != nil {
			return nil, err
		}
	}
	account := filepath.Base(stateDir)
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()

	var encoded string
	if value != nil {
		encoded = base64.RawStdEncoding.EncodeToString(value)
	}
	var saved []byte
	var err error
	switch runtime.GOOS {
	case "darwin":
		if value != nil {
			cmd := exec.CommandContext(ctx, "/usr/bin/security", "-i")
			cmd.Stdin = strings.NewReader("add-generic-password -U -s " + secretService + " -a " + account + " -w " + encoded + "\n")
			if err := cmd.Run(); err != nil {
				return nil, errors.New("could not save it in macOS Keychain")
			}
		}
		saved, err = exec.CommandContext(ctx, "/usr/bin/security", "find-generic-password", "-s", secretService, "-a", account, "-w").Output()
	case "linux":
		if value != nil {
			cmd := exec.CommandContext(ctx, "secret-tool", "store", "--label="+label, "service", secretService, "project", account)
			cmd.Stdin = strings.NewReader(encoded)
			if err := cmd.Run(); err != nil {
				return nil, errors.New("Linux credential storage requires secret-tool and an active Secret Service; you can use an environment variable instead")
			}
		}
		saved, err = exec.CommandContext(ctx, "secret-tool", "lookup", "service", secretService, "project", account).Output()
	case "windows":
		secretPath := filepath.Join(stateDir, "provider.dpapi")
		const protect = `$ErrorActionPreference='Stop'; $secret=[Console]::In.ReadToEnd(); ConvertTo-SecureString -String $secret -AsPlainText -Force | ConvertFrom-SecureString`
		const unprotect = `$ErrorActionPreference='Stop'; $secure=ConvertTo-SecureString ([Console]::In.ReadToEnd().Trim()); $bstr=[Runtime.InteropServices.Marshal]::SecureStringToBSTR($secure); try { [Console]::Write([Runtime.InteropServices.Marshal]::PtrToStringBSTR($bstr)) } finally { [Runtime.InteropServices.Marshal]::ZeroFreeBSTR($bstr) }`
		if value != nil {
			cmd := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command", protect)
			cmd.Stdin = strings.NewReader(encoded)
			sealed, err := cmd.Output()
			if err != nil {
				return nil, errors.New("could not encrypt it for this Windows user")
			}
			if err := writeState(secretPath, sealed, false); err != nil {
				return nil, err
			}
		}
		sealed, err := os.ReadFile(secretPath)
		if err != nil {
			return nil, err
		}
		cmd := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command", unprotect)
		cmd.Stdin = strings.NewReader(string(sealed))
		saved, err = cmd.Output()
		if err != nil {
			return nil, errors.New("could not decrypt it for this Windows user")
		}
	default:
		return nil, errors.New("use environment variables on this system")
	}
	if err != nil {
		return nil, errors.New("could not read it from the operating system credential store")
	}
	savedValue := strings.TrimSpace(string(saved))
	raw, err := base64.RawStdEncoding.DecodeString(savedValue)
	if err != nil || (value != nil && savedValue != encoded) {
		return nil, errors.New("could not verify the credential store result")
	}
	if value != nil {
		if err := writeState(marker, []byte(runtime.GOOS+"\n"), false); err != nil {
			return nil, err
		}
	}
	return raw, nil
}
