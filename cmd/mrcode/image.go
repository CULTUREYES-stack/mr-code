package main

import (
	"encoding/base64"
	"fmt"
	"os"
	"strings"
)

func readImage(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	if len(data) > 16<<20 {
		return "", fmt.Errorf("image too large (max 16 MiB)")
	}
	encoded := base64.StdEncoding.EncodeToString(data)
	return "data:image/" + formatFromPath(path) + ";base64," + encoded, nil
}

func formatFromPath(path string) string {
	ext := strings.TrimPrefix(strings.ToLower(extension(path)), ".")
	switch ext {
	case "png":
		return "png"
	case "jpg", "jpeg":
		return "jpeg"
	case "gif":
		return "gif"
	case "webp":
		return "webp"
	case "bmp":
		return "bmp"
	default:
		return "png"
	}
}

func extension(path string) string {
	for i := len(path) - 1; i >= 0; i-- {
		if path[i] == '.' {
			return path[i:]
		}
		if path[i] == '/' || path[i] == '\\' {
			return ""
		}
	}
	return ""
}

func (m *model) attachImage(path string) (string, error) {
	if _, err := readImage(path); err != nil {
		return "", err
	}
	return "[Image: " + path + "]", nil
}
