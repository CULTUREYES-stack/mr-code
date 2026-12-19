package scripts

import _ "embed"

//go:embed install.sh
var Install string

//go:embed install.ps1
var InstallWindows string
