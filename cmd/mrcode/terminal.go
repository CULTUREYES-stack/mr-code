package main

import (
	"encoding/base64"
	"os"
)

func osc52Copy(text string) {
	encoded := base64.StdEncoding.EncodeToString([]byte(text))
	os.Stdout.WriteString("\x1b]52;c;" + encoded + "\x1b\\")
}
