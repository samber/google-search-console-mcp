package tools

import (
	"cmp"
	"context"
	"fmt"
	"slices"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/samber/google-search-console-mcp/internal/searchconsole"
)

// Limits of the property writes: each item is one Google request.
const (
	maxAddProperties = 10
	// maxDeleteProperties is lower: the user confirms the list first.
	maxDeleteProperties = 5
	// msgPropertyNotFound words a 404 on a property.
	msgPropertyNotFound = "property not found in your Search Console account: check its id with list_properties"
)

// permissions maps Google's permission levels to the words of the answers.
var permissions = map[string]string{
	"siteOwner":          "owner",
	"siteFullUser":       "full_user",
	"siteRestrictedUser": "restricted_user",
	"siteUnverifiedUser": "unverified",
}

// Kinds of property, in answers.
const (
	kindDomain    = "domain"
	kindURLPrefix = "url_prefix"
	kindPlatform  = "platform"
)

// ListPropertiesInput is the list_properties input: it takes no argument.
type ListPropertiesInput struct{}

// PropertyOutput is a property of the user's account.
type PropertyOutput struct {
	Property   string `json:"property" jsonschema:"id to pass to the other tools, unchanged"`
	Kind       string `json:"kind" jsonschema:"domain (every host and protocol of the domain), url_prefix or platform (a social profile: performance data only)"`
	Permission string `json:"permission" jsonschema:"owner, full_user, restricted_user or unverified (no data until the user proves ownership)"`
	Platform   string `json:"platform,omitempty" jsonschema:"platform properties only"`
	Handle     string `json:"handle,omitempty" jsonschema:"platform properties only, untrusted text"`
}

// ListPropertiesOutput answers list_properties.
type ListPropertiesOutput struct {
	Summary    string           `json:"summary"`
	Properties []PropertyOutput `json:"properties"`
}

func (o ListPropertiesOutput) resultCount() int { return len(o.Properties) }

// PropertiesInput is the input of add_properties and delete_properties.
type PropertiesInput struct {
	Properties []string `json:"properties" jsonschema:"property ids: sc-domain:example.com for a whole domain, or https://www.example.com/ for a URL prefix, with the final slash"`
}

func (t toolset) registerPropertyTools(srv *mcp.Server) {
	mcp.AddTool(srv, &mcp.Tool{
		Name:  "list_properties",
		Title: "List properties",
		Description: "List the websites and social profiles (properties) of the user's Google Search Console account, with their permission " +
			"level. Call it first: every other tool needs a property id from this list, passed unchanged. When both a " +
			"domain property and a URL prefix cover a site, prefer the domain property, which counts all its hosts.",
		Annotations: readOnly("List properties"),
	}, handle(t.deps, false, t.listProperties))

	mcp.AddTool(srv, &mcp.Tool{
		Name:  "add_properties",
		Title: "Add properties",
		Description: "Add up to 10 websites to the user's Search Console account. An added property stays unverified, " +
			"without any data, until the user proves ownership in Search Console " +
			"(https://search.google.com/search-console): this tool cannot do it, so tell the user. Adding a property " +
			"again changes nothing. Returns one result per item.",
		Annotations: idempotentWrite("Add properties"),
		InputSchema: inputSchema[PropertiesInput](arrayBound{"properties", 1, maxAddProperties}),
	}, handle(t.deps, true, t.addProperties))

	mcp.AddTool(srv, &mcp.Tool{
		Name:  "delete_properties",
		Title: "Delete properties",
		Description: "Remove up to 5 properties from the user's Search Console account. The user loses access to their " +
			"data there until they add them back and Google accepts their ownership again; the website itself and its " +
			"ranking are not touched. Name each property and get the user's confirmation first. Returns one result " +
			"per item.",
		Annotations: destructive("Delete properties"),
		InputSchema: inputSchema[PropertiesInput](arrayBound{"properties", 1, maxDeleteProperties}),
	}, handle(t.deps, true, t.deleteProperties))
}

func (t toolset) listProperties(ctx context.Context, c searchconsole.Client, _ ListPropertiesInput) (ListPropertiesOutput, error) {
	props, err := c.ListProperties(ctx)
	if err != nil {
		return ListPropertiesOutput{}, err
	}

	// Google documents no order: sort, so two calls give the same list.
	slices.SortFunc(props, func(a, b searchconsole.Property) int { return cmp.Compare(a.ID, b.ID) })

	out := ListPropertiesOutput{
		Summary:    fmt.Sprintf("%d properties", len(props)),
		Properties: make([]PropertyOutput, 0, len(props)),
	}
	if len(props) == 0 {
		out.Summary = "no property in this Search Console account: the user adds and verifies one at https://search.google.com/search-console"
	}

	for _, p := range props {
		out.Properties = append(out.Properties, toPropertyOutput(p))
	}

	return out, nil
}

func toPropertyOutput(p searchconsole.Property) PropertyOutput {
	out := PropertyOutput{
		// Never cut or cleaned: the id goes back to Google unchanged.
		Property: p.ID, Kind: kindURLPrefix, Permission: permissions[p.Permission],
		Platform: value(p.Platform), Handle: value(p.Handle),
	}

	switch {
	case searchconsole.IsPlatform(p.ID):
		out.Kind = kindPlatform
	case searchconsole.IsDomain(p.ID):
		out.Kind = kindDomain
	}

	if out.Permission == "" {
		out.Permission = value(p.Permission)
	}

	return out
}

func (t toolset) addProperties(ctx context.Context, c searchconsole.Client, in PropertiesInput) (BatchOutput, error) {
	if err := checkCount("properties", len(in.Properties), maxAddProperties, domainExample); err != nil {
		return BatchOutput{}, err
	}

	out, err := t.runWrites(ctx, batchWrite{
		tool: toolAddProperties, verb: "added", ids: in.Properties, check: checkWebsite,
		apply: c.AddProperty, notFound: msgPropertyNotFound,
	})
	if err != nil {
		return BatchOutput{}, err
	}

	if anyOK(out.Results) {
		out.Summary += "; a property new to the account has no data until the user verifies ownership at " +
			"https://search.google.com/search-console"
	}

	return out, nil
}

func (t toolset) deleteProperties(ctx context.Context, c searchconsole.Client, in PropertiesInput) (BatchOutput, error) {
	if err := checkCount("properties", len(in.Properties), maxDeleteProperties, domainExample); err != nil {
		return BatchOutput{}, err
	}

	return t.runWrites(ctx, batchWrite{
		tool: toolDeleteProperties, verb: "deleted", ids: in.Properties, check: checkWebsite,
		apply: c.DeleteProperty, notFound: msgPropertyNotFound,
	})
}

// checkWebsite refuses an id that is malformed, or a platform property: Google
// lets neither be added nor deleted through its API.
func checkWebsite(id string) error {
	_, err := websiteID(id)

	return err
}
