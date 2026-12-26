// Package docs holds the user guide, so Mr. Code can look himself up in it.
package docs

import _ "embed"

//go:embed usage.md
var Usage string
