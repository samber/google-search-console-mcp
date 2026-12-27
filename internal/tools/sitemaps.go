package tools

import (
	"context"
	"errors"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/samber/google-search-console-mcp/internal/searchconsole"
)

// Limits of the sitemap tools.
const (
	// maxSitemapItems bounds a batch: one Google request per sitemap.
	maxSitemapItems = 10
	// defaultSitemapLimit and maxSitemapLimit bound list_sitemaps: a sitemap
	// index can hold 50,000 sitemaps, and Google returns them in one answer.
	defaultSitemapLimit = 100
	maxSitemapLimit     = 500
	// msgSitemapNotFound words a 404 on a sitemap.
	msgSitemapNotFound = "sitemap or property not found: check them with list_sitemaps and list_properties"
	// msgSitemapIndexRefused words a 400 on a sitemap index: Google answers it
	// for one it has not downloaded yet.
	msgSitemapIndexRefused = "Google cannot list this sitemap index: it may still be pending, or not be an index. " +
		"Call list_sitemaps without sitemap_index and check its pending and index fields"
)

// ListSitemapsInput is the list_sitemaps input.
type ListSitemapsInput struct {
	Property     string `json:"property" jsonschema:"property id from list_properties"`
	SitemapIndex string `json:"sitemap_index,omitempty" jsonschema:"URL of a sitemap index: list the sitemaps inside it instead of the submitted ones"`
	Limit        int    `json:"limit,omitempty" jsonschema:"1 to 500, default 100"`
}

// SitemapOutput is a sitemap of the Sitemaps report.
type SitemapOutput struct {
	Sitemap        string           `json:"sitemap" jsonschema:"URL of the sitemap"`
	Type           string           `json:"type,omitempty" jsonschema:"sitemap, atomFeed, rssFeed, urlList, patternSitemap, ocrSitemap or notSitemap"`
	Index          bool             `json:"index,omitempty" jsonschema:"true for a sitemap index: pass its URL as sitemap_index to list what is inside"`
	Pending        bool             `json:"pending,omitempty" jsonschema:"true while Google has not processed it"`
	LastSubmitted  string           `json:"last_submitted,omitempty" jsonschema:"RFC 3339"`
	LastDownloaded string           `json:"last_downloaded,omitempty" jsonschema:"RFC 3339, absent when Google never read it"`
	Errors         int64            `json:"errors" jsonschema:"problems with the sitemap itself"`
	Warnings       int64            `json:"warnings" jsonschema:"problems with URLs in the sitemap"`
	SubmittedURLs  map[string]int64 `json:"submitted_urls,omitempty" jsonschema:"number of URLs by kind of content (web, image, video, news...)"`
}

// ListSitemapsOutput answers list_sitemaps.
type ListSitemapsOutput struct {
	Summary  string          `json:"summary"`
	Sitemaps []SitemapOutput `json:"sitemaps"`
	Total    int             `json:"total" jsonschema:"sitemaps Google listed; higher than the number returned when limit cut the list"`
}

func (o ListSitemapsOutput) resultCount() int { return len(o.Sitemaps) }

// SitemapsInput is the input of submit_sitemaps and delete_sitemaps.
type SitemapsInput struct {
	Property string   `json:"property" jsonschema:"property id from list_properties"`
	Sitemaps []string `json:"sitemaps" jsonschema:"1 to 10 sitemap URLs such as https://www.example.com/sitemap.xml"`
}

func (t toolset) registerSitemapTools(srv *mcp.Server) {
	mcp.AddTool(srv, &mcp.Tool{
		Name:  "list_sitemaps",
		Title: "List sitemaps",
		Description: "List the sitemaps submitted for a property: when Google last read each, errors, warnings and how " +
			"many URLs it submits. It does not say how many of those URLs are indexed: Google no longer gives it. Use " +
			"inspect_urls for single pages.",
		Annotations: readOnly("List sitemaps"),
	}, handle(t.deps, false, t.listSitemaps))

	mcp.AddTool(srv, &mcp.Tool{
		Name:  "submit_sitemaps",
		Title: "Submit sitemaps",
		Description: "Submit up to 10 sitemaps of a property to Google, or ask Google to read them again. The files must " +
			"already be online. Google reads them later and decides alone what to index. Submitting one again is " +
			"harmless. Returns one result per item.",
		Annotations: idempotentWrite("Submit sitemaps"),
		InputSchema: inputSchema[SitemapsInput](arrayBound{"sitemaps", 1, maxSitemapItems}),
	}, handle(t.deps, true, t.submitSitemaps))

	mcp.AddTool(srv, &mcp.Tool{
		Name:  "delete_sitemaps",
		Title: "Delete sitemaps",
		Description: "Remove up to 10 sitemaps from the Sitemaps report of a property. It does not delete the files, nor " +
			"remove any page from Google Search. Name each sitemap and get the user's confirmation first. Returns one " +
			"result per item.",
		Annotations: destructive("Delete sitemaps"),
		InputSchema: inputSchema[SitemapsInput](arrayBound{"sitemaps", 1, maxSitemapItems}),
	}, handle(t.deps, true, t.deleteSitemaps))
}

func (t toolset) listSitemaps(ctx context.Context, c searchconsole.Client, in ListSitemapsInput) (ListSitemapsOutput, error) {
	property, err := websiteID(in.Property)
	if err != nil {
		return ListSitemapsOutput{}, err
	}

	if in.SitemapIndex != "" {
		if err := checkSitemap(in.SitemapIndex); err != nil {
			return ListSitemapsOutput{}, err
		}
	}

	limit, err := clampLimit(in.Limit, defaultSitemapLimit, maxSitemapLimit)
	if err != nil {
		return ListSitemapsOutput{}, err
	}

	maps, err := c.ListSitemaps(ctx, property, in.SitemapIndex)
	if err != nil {
		if in.SitemapIndex != "" && errors.Is(err, searchconsole.ErrInvalidArgument) {
			return ListSitemapsOutput{}, newInputError(msgSitemapIndexRefused)
		}

		return ListSitemapsOutput{}, mapError(err, msgSitemapNotFound)
	}

	out := ListSitemapsOutput{Total: len(maps), Sitemaps: make([]SitemapOutput, 0, min(limit, len(maps)))}
	for _, m := range maps[:min(limit, len(maps))] {
		out.Sitemaps = append(out.Sitemaps, toSitemapOutput(m))
	}

	out.Summary = fmt.Sprintf("%d of %d sitemaps", len(out.Sitemaps), out.Total)

	return out, nil
}

func toSitemapOutput(m searchconsole.Sitemap) SitemapOutput {
	out := SitemapOutput{
		Sitemap: value(m.URL), Type: value(m.Type), Index: m.Index, Pending: m.Pending,
		LastSubmitted: m.LastSubmitted, LastDownloaded: m.LastDownloaded, Errors: m.Errors, Warnings: m.Warnings,
	}

	for _, content := range m.Contents {
		if out.SubmittedURLs == nil {
			out.SubmittedURLs = make(map[string]int64, len(m.Contents))
		}

		out.SubmittedURLs[value(content.Type)] += content.Submitted
	}

	return out
}

func (t toolset) submitSitemaps(ctx context.Context, c searchconsole.Client, in SitemapsInput) (BatchOutput, error) {
	return t.writeSitemaps(ctx, in, toolSubmitSitemaps, "submitted", c.SubmitSitemap)
}

func (t toolset) deleteSitemaps(ctx context.Context, c searchconsole.Client, in SitemapsInput) (BatchOutput, error) {
	return t.writeSitemaps(ctx, in, toolDeleteSitemaps, "deleted", c.DeleteSitemap)
}

func (t toolset) writeSitemaps(ctx context.Context, in SitemapsInput, tool, verb string,
	apply func(ctx context.Context, property, sitemap string) error,
) (BatchOutput, error) {
	property, err := websiteID(in.Property)
	if err != nil {
		return BatchOutput{}, err
	}

	if err := checkCount("sitemaps", len(in.Sitemaps), maxSitemapItems, sitemapExample); err != nil {
		return BatchOutput{}, err
	}

	return t.runWrites(ctx, batchWrite{
		tool: tool, verb: verb, ids: in.Sitemaps, check: checkSitemap, notFound: msgSitemapNotFound,
		apply: func(ctx context.Context, sitemap string) error { return apply(ctx, property, sitemap) },
	})
}

func checkSitemap(s string) error {
	if !searchconsole.ValidURL(s) {
		return newInputError(fmt.Sprintf("a sitemap must be a full URL such as %q", sitemapExample))
	}

	return nil
}
