// SPDX-License-Identifier: GPL-3.0-only
package main

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/idna"
)

const (
	maxGeoFile     = 128 << 20
	maxRuleEntries = 20_000
)

type geoSource struct {
	ID, Name, Kind, URL string
}

var geoSources = []geoSource{
	{"runetfreedom-geoip", "Runetfreedom", "geoip", "https://raw.githubusercontent.com/runetfreedom/russia-v2ray-rules-dat/release/geoip.dat"},
	{"roscomvpn-geoip", "RoscomVPN", "geoip", "https://github.com/hydraponique/roscomvpn-geoip/releases/latest/download/geoip.dat"},
	{"runetfreedom-geosite", "Runetfreedom", "geosite", "https://raw.githubusercontent.com/runetfreedom/russia-v2ray-rules-dat/release/geosite.dat"},
	{"roscomvpn-geosite", "RoscomVPN", "geosite", "https://github.com/hydraponique/roscomvpn-geosite/releases/latest/download/geosite.dat"},
}

type geoBase struct {
	dir string
	mu  sync.Mutex
}

type geoView struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	Installed bool   `json:"installed"`
	Updated   int64  `json:"updated_at"`
}

func (g *geoBase) path(source geoSource) string { return filepath.Join(g.dir, source.ID+".dat") }

func (g *geoBase) list() []geoView {
	views := make([]geoView, len(geoSources))
	for i, source := range geoSources {
		views[i] = geoView{ID: source.ID, Name: source.Name, Kind: source.Kind}
		if info, err := os.Stat(g.path(source)); err == nil {
			views[i].Installed, views[i].Updated = true, info.ModTime().Unix()
		}
	}
	return views
}

// update downloads the databases; with missingOnly the installed ones are left alone.
func (g *geoBase) update(ctx context.Context, missingOnly bool) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := os.MkdirAll(g.dir, 0700); err != nil {
		return err
	}
	var failed []string
	for _, source := range geoSources {
		if _, err := os.Stat(g.path(source)); err == nil && missingOnly {
			continue
		}
		if err := g.download(ctx, source); err != nil {
			failed = append(failed, source.Name+" "+source.Kind)
		}
	}
	if len(failed) != 0 {
		return failure(502, "geo_download", "Не удалось загрузить: "+strings.Join(failed, ", "))
	}
	return nil
}

func (g *geoBase) download(ctx context.Context, source geoSource) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, source.URL, nil)
	if err != nil {
		return err
	}
	client := &http.Client{Timeout: 3 * time.Minute, CheckRedirect: func(next *http.Request, via []*http.Request) error {
		host := next.URL.Hostname()
		if len(via) > 5 || next.URL.Scheme != "https" || host != "github.com" && !strings.HasSuffix(host, ".githubusercontent.com") {
			return errors.New("unexpected redirect")
		}
		return nil
	}}
	response, err := client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	data, err := io.ReadAll(io.LimitReader(response.Body, maxGeoFile+1))
	if err != nil {
		return err
	}
	if response.StatusCode != http.StatusOK || len(data) > maxGeoFile || len(geoTags(data)) == 0 {
		return fmt.Errorf("unusable database: HTTP %d, %d bytes", response.StatusCode, len(data))
	}
	return writePrivateFile(g.path(source), data)
}

func (g *geoBase) suggestions(prefix string) []string {
	prefix = strings.ToLower(strings.TrimSpace(prefix))
	found := map[string]bool{}
	for _, source := range geoSources {
		if !strings.HasPrefix(source.Kind+":", prefix) && !strings.HasPrefix(prefix, source.Kind+":") {
			continue
		}
		data, err := os.ReadFile(g.path(source))
		if err != nil {
			continue
		}
		for _, tag := range geoTags(data) {
			for _, name := range []string{source.Kind + ":" + tag, source.Kind + ":" + source.ID + ":" + tag} {
				if strings.HasPrefix(name, prefix) {
					found[name] = true
				}
			}
		}
	}
	names := make([]string, 0, len(found))
	for name := range found {
		names = append(names, name)
	}
	slices.Sort(names)
	return names[:min(len(names), 500)]
}

func (g *geoBase) entries(selector string) ([]string, error) {
	parts := strings.Split(selector, ":")
	if len(parts) != 2 && len(parts) != 3 {
		return nil, failure(400, "bad_selector", "Некорректная категория: "+selector)
	}
	for _, source := range geoSources {
		if source.Kind != parts[0] || len(parts) == 3 && source.ID != parts[1] {
			continue
		}
		data, err := os.ReadFile(g.path(source))
		if err != nil {
			continue
		}
		if entries, found, err := geoEntries(data, source.Kind, parts[len(parts)-1]); err != nil {
			return nil, failure(400, "bad_selector", selector+": "+err.Error())
		} else if found {
			if len(entries) == 0 {
				return nil, failure(400, "bad_selector", "В категории "+selector+" нет поддерживаемых записей")
			}
			return entries, nil
		}
	}
	return nil, failure(400, "bad_selector", "Нет категории "+selector+" в установленных геобазах")
}

// The databases are protobuf lists of categories (v2ray geoip.dat and geosite.dat).
type protoField struct {
	number int
	value  uint64
	data   []byte // nil unless the field is length-delimited
}

func protoFields(data []byte) ([]protoField, error) {
	broken := errors.New("повреждённая геобаза")
	var fields []protoField
	for len(data) > 0 {
		tag, size := binary.Uvarint(data)
		if size <= 0 || tag>>3 == 0 {
			return nil, broken
		}
		data = data[size:]
		field := protoField{number: int(tag >> 3)}
		switch tag & 7 {
		case 0:
			if field.value, size = binary.Uvarint(data); size <= 0 {
				return nil, broken
			}
			data = data[size:]
		case 1, 5:
			size = 8
			if tag&7 == 5 {
				size = 4
			}
			if len(data) < size {
				return nil, broken
			}
			data = data[size:]
		case 2:
			length, size := binary.Uvarint(data)
			if size <= 0 || length > uint64(len(data)-size) {
				return nil, broken
			}
			field.data = data[size : size+int(length) : size+int(length)]
			data = data[size+int(length):]
		default:
			return nil, broken
		}
		fields = append(fields, field)
	}
	return fields, nil
}

var geoTagPattern = regexp.MustCompile(`^[a-z0-9_.-]{1,128}$`)

// categoryTag reads only the first fields: the tag comes before the entries.
func categoryTag(category []byte) string {
	if len(category) < 2 || category[0] != 1<<3|2 {
		return ""
	}
	length, size := binary.Uvarint(category[1:])
	if size <= 0 || length > uint64(len(category)-1-size) {
		return ""
	}
	tag := strings.ToLower(string(category[1+size : 1+size+int(length)]))
	if !geoTagPattern.MatchString(tag) {
		return ""
	}
	return tag
}

func geoTags(data []byte) []string {
	categories, err := protoFields(data)
	if err != nil {
		return nil
	}
	var tags []string
	for _, category := range categories {
		if tag := categoryTag(category.data); category.number == 1 && tag != "" {
			tags = append(tags, tag)
		}
	}
	return tags
}

func geoEntries(data []byte, kind, tag string) (entries []string, found bool, err error) {
	categories, err := protoFields(data)
	if err != nil {
		return nil, false, err
	}
	for _, category := range categories {
		if category.number != 1 || categoryTag(category.data) != tag {
			continue
		}
		items, err := protoFields(category.data)
		if err != nil {
			return nil, false, err
		}
		for _, item := range items {
			if kind == "geoip" && item.number == 3 && item.data == nil && item.value == 1 {
				return nil, true, errors.New("обратные категории GeoIP не поддерживаются")
			}
			if item.number != 2 || item.data == nil {
				continue
			}
			record, err := protoFields(item.data)
			if err != nil {
				return nil, false, err
			}
			if entry := geoEntry(kind, record); entry != "" {
				entries = append(entries, entry)
			}
		}
		return entries, true, nil
	}
	return nil, false, nil
}

func geoEntry(kind string, record []protoField) string {
	var number uint64
	var value []byte
	if kind == "geoip" { // CIDR{ip=1, prefix=2}
		for _, field := range record {
			if field.number == 1 {
				value = field.data
			} else if field.number == 2 {
				number = field.value
			}
		}
		if len(value) != 4 || number > 32 {
			return ""
		}
		return fmt.Sprintf("%d.%d.%d.%d/%d", value[0], value[1], value[2], value[3], number)
	}
	for _, field := range record { // Domain{type=1, value=2}
		if field.number == 1 {
			number = field.value
		} else if field.number == 2 {
			value = field.data
		}
	}
	host := strings.TrimPrefix(strings.ToLower(string(value)), ".")
	switch {
	case number == 2 && (routingHost.MatchString(host) || routingZone.MatchString(host)):
		return "*." + host
	case number == 3 && routingHost.MatchString(host):
		return host
	}
	return "" // keywords and regular expressions cannot be matched by the server
}

var (
	ipv4Shape   = regexp.MustCompile(`^[0-9.]+(?:/[0-9]+)?(?:-[0-9.]+)?$`)
	routingHost = regexp.MustCompile(`^(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)
	routingZone = regexp.MustCompile(`^(?:[a-z]{2,63}|xn--[a-z0-9][a-z0-9-]{0,57}[a-z0-9])$`)
)

func compileSelector(selector string) (value string, network bool, err error) {
	if ipv4Shape.MatchString(selector) {
		return selector, true, nil
	}
	exact := strings.HasPrefix(selector, "full:")
	host := strings.TrimPrefix(strings.TrimPrefix(strings.TrimPrefix(selector, "full:"), "domain:"), "*.")
	if strings.Contains(host, ":") {
		return "", false, failure(400, "bad_selector", "Неизвестный тип правила или IPv6-адрес: "+selector)
	}
	ascii, _ := idna.Lookup.ToASCII(strings.TrimSuffix(host, "."))
	zone := (strings.HasPrefix(selector, "*.") || strings.HasPrefix(selector, "domain:")) && routingZone.MatchString(ascii)
	if len(ascii) > 253 || !routingHost.MatchString(ascii) && !zone {
		return "", false, failure(400, "bad_selector", "Некорректный домен: "+selector)
	}
	if exact {
		return ascii, false, nil
	}
	return "*." + ascii, false, nil
}

func (p *panel) compileRule(ctx context.Context, selectors []string) (routingRule, error) {
	rule := routingRule{Selectors: []string{}, Networks: []string{}, Domains: []string{}}
	seen := map[string]bool{}
	add := func(list *[]string, value string) {
		if !seen[value] {
			seen[value] = true
			*list = append(*list, value)
		}
	}
	for _, selector := range selectors {
		selector = strings.ToLower(strings.TrimSpace(selector))
		if selector == "" || slices.Contains(rule.Selectors, selector) {
			continue
		}
		rule.Selectors = append(rule.Selectors, selector)
		isIP := strings.HasPrefix(selector, "geoip:")
		if !isIP && !strings.HasPrefix(selector, "geosite:") {
			value, network, err := compileSelector(selector)
			if err != nil {
				return rule, err
			}
			if network {
				add(&rule.Networks, value)
			} else {
				add(&rule.Domains, value)
			}
			continue
		}
		entries, err := p.geo.entries(selector)
		if err != nil {
			// Perhaps the databases were never downloaded.
			downloadErr := p.geo.update(ctx, true)
			if entries, err = p.geo.entries(selector); err != nil {
				if downloadErr != nil {
					return rule, downloadErr
				}
				return rule, err
			}
		}
		for _, entry := range entries {
			if isIP {
				add(&rule.Networks, entry)
			} else {
				add(&rule.Domains, entry)
			}
		}
	}
	if len(rule.Selectors) == 0 || len(rule.Selectors) > 64 {
		return rule, failure(400, "bad_request", "В правиле должно быть от 1 до 64 записей")
	}
	if len(rule.Networks)+len(rule.Domains) > maxRuleEntries {
		return rule, failure(400, "rule_too_big", "В правиле больше 20 000 записей. Разделите категории на несколько правил")
	}
	return rule, nil
}
