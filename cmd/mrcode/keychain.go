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
}

func providerKeychain(stateDir string, profile *providerProfile) (providerProfile, error) {
	marker := filepath.Join(stateDir, "remembered-provider")
	if profile == nil {
		if _, err := os.Stat(marker); err != nil {
			return providerProfile{}, err
		}
	}
	account := filepath.Base(stateDir)
	const service = "MrCode.Provider"
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()

	var encoded string
	if profile != nil {
		data, err := json.Marshal(profile)
		if err != nil {
			return providerProfile{}, err
		}
		encoded = base64.RawStdEncoding.EncodeToString(data)
	}
	var saved []byte
	var err error
	switch runtime.GOOS {
	case "darwin":
		if profile != nil {
			cmd := exec.CommandContext(ctx, "/usr/bin/security", "-i")
			cmd.Stdin = strings.NewReader("add-generic-password -U -s " + service + " -a " + account + " -w " + encoded + "\n")
			if err := cmd.Run(); err != nil {
				return providerProfile{}, errors.New("could not save the provider in macOS Keychain")
			}
		}
		saved, err = exec.CommandContext(ctx, "/usr/bin/security", "find-generic-password", "-s", service, "-a", account, "-w").Output()
	case "linux":
		if profile != nil {
			cmd := exec.CommandContext(ctx, "secret-tool", "store", "--label=Mr. Code provider", "service", service, "project", account)
			cmd.Stdin = strings.NewReader(encoded)
			if err := cmd.Run(); err != nil {
				return providerProfile{}, errors.New("Linux credential storage requires secret-tool and an active Secret Service; you can use a provider environment key")
			}
		}
		saved, err = exec.CommandContext(ctx, "secret-tool", "lookup", "service", service, "project", account).Output()
	case "windows":
		secretPath := filepath.Join(stateDir, "provider.dpapi")
		const protect = `$ErrorActionPreference='Stop'; $secret=[Console]::In.ReadToEnd(); ConvertTo-SecureString -String $secret -AsPlainText -Force | ConvertFrom-SecureString`
		const unprotect = `$ErrorActionPreference='Stop'; $secure=ConvertTo-SecureString ([Console]::In.ReadToEnd().Trim()); $bstr=[Runtime.InteropServices.Marshal]::SecureStringToBSTR($secure); try { [Console]::Write([Runtime.InteropServices.Marshal]::PtrToStringBSTR($bstr)) } finally { [Runtime.InteropServices.Marshal]::ZeroFreeBSTR($bstr) }`
		if profile != nil {
			cmd := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command", protect)
			cmd.Stdin = strings.NewReader(encoded)
			sealed, err := cmd.Output()
			if err != nil {
				return providerProfile{}, errors.New("could not encrypt the provider for this Windows user")
			}
			if err := writeState(secretPath, sealed, false); err != nil {
				return providerProfile{}, err
			}
		}
		sealed, err := os.ReadFile(secretPath)
		if err != nil {
			return providerProfile{}, err
		}
		cmd := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command", unprotect)
		cmd.Stdin = strings.NewReader(string(sealed))
		saved, err = cmd.Output()
		if err != nil {
			return providerProfile{}, errors.New("could not decrypt the provider for this Windows user")
		}
	default:
		return providerProfile{}, errors.New("use provider environment variables on this system")
	}
	if err != nil {
		return providerProfile{}, errors.New("could not read the provider from the operating system credential store")
	}
	savedValue := strings.TrimSpace(string(saved))
	raw, err := base64.RawStdEncoding.DecodeString(savedValue)
	var result providerProfile
	if err != nil || json.Unmarshal(raw, &result) != nil || (profile != nil && savedValue != encoded) {
		return providerProfile{}, errors.New("could not verify the credential store result")
	}
	if profile != nil {
		if err := writeState(marker, []byte(runtime.GOOS+"\n"), false); err != nil {
			return providerProfile{}, err
		}
	}
	return result, nil
}
