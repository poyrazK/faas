// adr: 20261123180000

// Package docs embeds the customer docs pages that ship in the gregale CLI
// and the management MCP server. pkg/docsindex reads them and generates
// shipped.go, the list of pages. Only listed pages are embedded: internal and
// dark pages must never be in a binary customers download.
package docs

// ShippedPage is one embedded page.
type ShippedPage struct {
	// Slug is the page's route under /docs.
	Slug string
	// File is the page's path in Files.
	File string
	// Capabilities is set on a preview page only: any of them unlocks it.
	Capabilities []string
}
