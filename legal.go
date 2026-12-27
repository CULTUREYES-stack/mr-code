// Package legal holds the licenses that go with the program.
package legal

import _ "embed"

//go:embed LICENSE
var License string

//go:embed THIRD_PARTY_NOTICES.txt
var Notices string
