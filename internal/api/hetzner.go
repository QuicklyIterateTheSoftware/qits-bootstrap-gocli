package api

import (
	"context"
	"encoding/json"
	"strings"
)

// HetznerZone is the domain's zone at Hetzner (qits-2293): the RRSets labelled
// qits-exposure=<public|private>, every page, and the one write a cold boot makes.
//
// WHO WRITES. qits-dns owns the zone (qits-3256). It runs only after the seed deploys, and no edge
// writes records any more, so before then nothing would write the names the boot needs. This run
// writes them: registry.qits.<domain> with this host's address when it is missing (Create), and the
// private names at the seed deploys, in qits-dns's own shape — same label, same TTL, CNAME values absolute — so qits-dns
// adopts them with no change. It never changes a record without
// the label.
//
// WHY THE ZONE IS ASKED RATHER THAN A RESOLVER. A lookup of a name before its record exists caches
// NXDOMAIN for the zone's negative TTL — an hour on wohlben.eu — in the host's resolver and
// dockerd's alike, so a correct record arriving a minute later still stalls the boot. The API
// answers what the zone holds and caches nothing.
//
// Same endpoint and labels as qits-edge-service's acme/HetznerAddressRecords. Hetzner is no qits
// service, so there is no pact row for it, and the type is named off the *API pattern the call
// guard runs. THE TOKEN IS A HEADER AND NOTHING ELSE: no failure text carries it.
type HetznerZone struct {
	http  Requester
	api   string
	token string
	zone  string
}

// HetznerAPI is Hetzner Cloud's API root.
const HetznerAPI = "https://api.hetzner.cloud/v1"

// The edge's ownership label, and its two values.
const (
	OwnerLabel = "qits-exposure"
	Public     = "public"
	Private    = "private"
)

const hetznerPageSize = 100

// HetznerTTL is qits-dns's TTL for every record it writes (zone.TTL).
const HetznerTTL = 60

// RrSet is one RRSet: its name relative to the zone (@ for the apex), its type, its values.
type RrSet struct {
	Name   string
	Type   string
	Values []string
	TTL    int
}

// Listing is what one read found, or why it found nothing: Failure is "" on a good read.
type Listing struct {
	RrSets  []RrSet
	Failure string
}

// OK is a good read.
func (l Listing) OK() bool { return l.Failure == "" }

// NewHetznerZone is the zone at Hetzner's API root; api "" is HetznerAPI.
func NewHetznerZone(http Requester, api, token, zone string) *HetznerZone {
	if api == "" {
		api = HetznerAPI
	}
	return &HetznerZone{http: http, api: api, token: token, zone: strings.ToLower(zone)}
}

func (z *HetznerZone) headers() map[string]string {
	return map[string]string{"Authorization": "Bearer " + z.token, "Accept": "application/json"}
}

// page is the url of one page of the RRSets labelled qits-exposure=<exposure>.
func (z *HetznerZone) page(exposure string, page int) string {
	return z.api + "/zones/" + PathEncode(z.zone) + "/rrsets?label_selector=" +
		PathEncode(OwnerLabel+"="+exposure) + "&per_page=" + itoa(hetznerPageSize) + "&page=" + itoa(page)
}

// Labelled is every RRSet labelled qits-exposure=<exposure>, following meta.pagination.next_page
// to the end. A refused or unreadable page is the whole read's failure: half a zone would read as
// records missing.
func (z *HetznerZone) Labelled(ctx context.Context, exposure string) Listing {
	var found []RrSet
	page := 1
	for {
		answer := z.http.Get(ctx, z.page(exposure, page), z.headers())
		if !answer.OK() {
			return Listing{Failure: "zones/" + z.zone + "/rrsets answered " + answer.Describe()}
		}
		body := Parse(answer.Body)
		if !body.Path("rrsets").IsArray() {
			return Listing{Failure: "zones/" + z.zone + "/rrsets answered no rrsets list"}
		}
		for _, rrset := range body.Path("rrsets").Elements() {
			values := []string{}
			for _, record := range rrset.Path("records").Elements() {
				values = append(values, record.Path("value").AsText())
			}
			found = append(found, RrSet{Name: rrset.Path("name").AsText(), Type: rrset.Path("type").AsText(),
				Values: values, TTL: rrset.Path("ttl").AsInt(HetznerTTL)})
		}
		next := body.Path("meta").Path("pagination").Path("next_page")
		if !next.IsInt() || next.AsInt(0) <= page {
			return Listing{RrSets: found}
		}
		page = next.AsInt(0)
	}
}

// Create creates one RRSet labelled qits-exposure=<exposure>, as qits-dns's Hetzner.Create does.
// Hetzner answers 409 when the name and type exist already: the caller reads that as "someone
// else's record" and changes nothing. name is relative to the zone, as Hetzner names it
// (registry.qits).
func (z *HetznerZone) Create(ctx context.Context, name, typ string, values []string, exposure string) Response {
	records := []map[string]string{}
	for _, v := range values {
		if typ == "CNAME" && !strings.HasSuffix(v, ".") {
			v += "."
		}
		records = append(records, map[string]string{"value": v})
	}
	body := mustJSON(struct {
		Name    string              `json:"name"`
		Type    string              `json:"type"`
		TTL     int                 `json:"ttl"`
		Labels  map[string]string   `json:"labels"`
		Records []map[string]string `json:"records"`
	}{name, typ, HetznerTTL, map[string]string{OwnerLabel: exposure}, records})
	return z.http.PostJSON(ctx, z.api+"/zones/"+PathEncode(z.zone)+"/rrsets", body, z.headers())
}

// SetRecords replaces the values of one RRSet, as qits-dns's Hetzner.SetRecords does.
func (z *HetznerZone) SetRecords(ctx context.Context, name, typ string, values []string) Response {
	records := []map[string]string{}
	for _, v := range values {
		records = append(records, map[string]string{"value": v})
	}
	body := mustJSON(map[string]any{"records": records})
	return z.http.PostJSON(ctx, z.rrset(name, typ)+"/actions/set_records", body, z.headers())
}

// SetExposure sets one RRSet's ownership label, as qits-dns's Hetzner.SetLabels does.
func (z *HetznerZone) SetExposure(ctx context.Context, name, typ, exposure string) Response {
	body := mustJSON(map[string]any{"labels": map[string]string{OwnerLabel: exposure}})
	return z.http.PutJSON(ctx, z.rrset(name, typ), body, z.headers())
}

// ChangeTTL sets one RRSet's TTL to HetznerTTL, as qits-dns's Hetzner.ChangeTTL does.
func (z *HetznerZone) ChangeTTL(ctx context.Context, name, typ string) Response {
	return z.http.PostJSON(ctx, z.rrset(name, typ)+"/actions/change_ttl", `{"ttl":60}`, z.headers())
}

// Delete deletes one RRSet, as qits-dns's Hetzner.Delete does; one already gone is no error.
func (z *HetznerZone) Delete(ctx context.Context, name, typ string) Response {
	answer := z.http.Delete(ctx, z.rrset(name, typ), z.headers())
	if answer.Status == 404 {
		return Response{Status: 204}
	}
	return answer
}

func (z *HetznerZone) rrset(name, typ string) string {
	return z.api + "/zones/" + PathEncode(z.zone) + "/rrsets/" + PathEncode(name) + "/" + PathEncode(typ)
}

func mustJSON(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		panic(err) // only fixed shapes of strings are marshalled here
	}
	return string(raw)
}
