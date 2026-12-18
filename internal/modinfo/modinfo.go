// Package modinfo reads modinfo.json out of a mod zip.
//
// The game parses modinfo.json with Newtonsoft in lenient mode, so real-world
// files contain comments, trailing commas and arbitrary key casing. We strip
// the first two; encoding/json already matches keys case-insensitively.
package modinfo

import (
	"archive/zip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"
)

type Info struct {
	Type             string            `json:"type"`
	Name             string            `json:"name"`
	ModID            string            `json:"modid"`
	Version          string            `json:"version"`
	Side             string            `json:"side"`
	RequiredOnClient *bool             `json:"requiredOnClient"`
	RequiredOnServer *bool             `json:"requiredOnServer"`
	Dependencies     map[string]string `json:"dependencies"`
}

var ErrNoModInfo = errors.New("zip has no modinfo.json")

// BaseGameIDs are dependencies satisfied by the game itself.
var BaseGameIDs = map[string]bool{"game": true, "survival": true, "creative": true}

// ModDeps returns dependencies on other mods (base game ids removed), lowercased.
func (i *Info) ModDeps() map[string]string {
	out := map[string]string{}
	for k, v := range i.Dependencies {
		k = strings.ToLower(strings.TrimSpace(k))
		if !BaseGameIDs[k] {
			out[k] = strings.TrimSpace(v)
		}
	}
	return out
}

func ReadZip(zipPath string) (*Info, error) {
	z, err := zip.OpenReader(zipPath)
	if err != nil {
		return nil, err
	}
	defer z.Close()

	// Prefer the root file; tolerate a single wrapping folder.
	var found *zip.File
	for _, f := range z.File {
		name := strings.TrimPrefix(f.Name, "./")
		if !strings.EqualFold(path.Base(name), "modinfo.json") {
			continue
		}
		depth := strings.Count(name, "/")
		if depth == 0 {
			found = f
			break
		}
		if depth == 1 && found == nil {
			found = f
		}
	}
	if found == nil {
		return nil, ErrNoModInfo
	}
	rc, err := found.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	raw, err := io.ReadAll(io.LimitReader(rc, 1<<20))
	if err != nil {
		return nil, err
	}
	return Parse(raw)
}

func Parse(raw []byte) (*Info, error) {
	raw = []byte(strings.TrimPrefix(string(raw), "\ufeff"))
	var info Info
	if err := json.Unmarshal(clean(raw), &info); err != nil {
		return nil, fmt.Errorf("parse modinfo.json: %w", err)
	}
	info.ModID = strings.ToLower(info.ModID)
	return &info, nil
}

// clean removes // and /* */ comments and trailing commas outside strings.
func clean(in []byte) []byte {
	out := make([]byte, 0, len(in))
	inStr, esc := false, false
	for i := 0; i < len(in); i++ {
		c := in[i]
		if inStr {
			out = append(out, c)
			switch {
			case esc:
				esc = false
			case c == '\\':
				esc = true
			case c == '"':
				inStr = false
			}
			continue
		}
		switch {
		case c == '"':
			inStr = true
			out = append(out, c)
		case c == '/' && i+1 < len(in) && in[i+1] == '/':
			for i < len(in) && in[i] != '\n' {
				i++
			}
			out = append(out, '\n')
		case c == '/' && i+1 < len(in) && in[i+1] == '*':
			i += 2
			for i+1 < len(in) && !(in[i] == '*' && in[i+1] == '/') {
				i++
			}
			i++
		case c == '}' || c == ']':
			// drop a trailing comma before this closer
			j := len(out) - 1
			for j >= 0 && (out[j] == ' ' || out[j] == '\t' || out[j] == '\n' || out[j] == '\r') {
				j--
			}
			if j >= 0 && out[j] == ',' {
				out = append(out[:j], out[j+1:]...)
			}
			out = append(out, c)
		default:
			out = append(out, c)
		}
	}
	return out
}
