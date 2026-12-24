package security

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/0xandi/foghorn/kit/core"
	"github.com/0xandi/foghorn/kit/sources"
)

// kevCatalog is the part of CISA's KEV JSON that Foghorn reads.
type kevCatalog struct {
	Vulnerabilities []struct {
		CVEID             string `json:"cveID"`
		VendorProject     string `json:"vendorProject"`
		Product           string `json:"product"`
		VulnerabilityName string `json:"vulnerabilityName"`
		DateAdded         string `json:"dateAdded"` // YYYY-MM-DD
		ShortDescription  string `json:"shortDescription"`
		RequiredAction    string `json:"requiredAction"`
	} `json:"vulnerabilities"`
}

// FetchKEV downloads the CISA KEV catalogue (conditional GET) and returns
// one entry per vulnerability: GUID = cveID, Title = "<vendor> <product>:
// <vulnerabilityName>", Text = shortDescription plus required action, URL =
// "https://nvd.nist.gov/vuln/detail/<cveID>", Published = dateAdded,
// Keys = [cveID], KEV = true, Vendor = vendorProject, Product = product.
// A catalogue without vulnerabilities is an error, not an empty result.
// When www.cisa.gov does not give it, CISA's copy on GitHub is read.
func (c *Client) FetchKEV(ctx context.Context, etag, lastModified string) (sources.Result, error) {
	body, res, err := c.Get(ctx, c.KEVURL, etag, lastModified, maxKEVBytes)
	if err != nil && c.KEVURL == DefaultKEVURL && ctx.Err() == nil {
		var err2 error
		if body, res, err2 = c.Get(ctx, kevMirror, etag, lastModified, maxKEVBytes); err2 != nil {
			return res, fmt.Errorf("%w; the copy on GitHub: %w", err, err2)
		}
		err = nil
	}
	if err != nil || res.NotModified {
		return res, err
	}
	var cat kevCatalog
	if err := json.Unmarshal(body, &cat); err != nil {
		return sources.Result{}, fmt.Errorf("parse KEV catalogue: %w", err)
	}
	if len(cat.Vulnerabilities) == 0 {
		return sources.Result{}, errors.New("KEV catalogue lists no vulnerabilities")
	}
	for _, v := range cat.Vulnerabilities {
		cve := strings.TrimSpace(v.CVEID)
		if cve == "" {
			continue
		}
		text := strings.TrimSpace(v.ShortDescription)
		if action := strings.TrimSpace(v.RequiredAction); action != "" {
			text += "\nRequired action: " + action
		}
		added, _ := time.Parse(time.DateOnly, v.DateAdded) // zero if unreadable
		en := core.Entry{
			GUID:      cve,
			Title:     v.VendorProject + " " + v.Product + ": " + v.VulnerabilityName,
			URL:       "https://nvd.nist.gov/vuln/detail/" + cve,
			Text:      sources.Cut(strings.TrimSpace(text), core.MaxTextBytes),
			Published: added,
			Keys:      []string{cve},
		}
		en.SetExtra(Fields{KEV: true, Vendor: v.VendorProject, Product: v.Product})
		res.Entries = append(res.Entries, en)
	}
	return res, nil
}
