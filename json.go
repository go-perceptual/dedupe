package main

import (
	"encoding/json"
	"io"

	"github.com/go-perceptual/dedupe/find"
)

// The JSON report. Like the text one, it carries what was read beside what was
// found: incomplete is true when a path could not be read.
type jsonReport struct {
	Roots      int               `json:"roots"`
	Walked     int               `json:"walked"`
	Images     int               `json:"images"`
	Recordings int               `json:"recordings"`
	Videos     int               `json:"videos"`
	NotMedia   int               `json:"notMedia"`
	Hashed     map[find.Kind]int `json:"hashed,omitempty"`
	Skipped    int               `json:"skipped"`
	Groups     []jsonGroup       `json:"groups"`
	Errors     []string          `json:"errors,omitempty"`
	Incomplete bool              `json:"incomplete"`
}

type jsonGroup struct {
	Kind        string      `json:"kind"`
	Distance    int         `json:"distance,omitempty"`
	Score       float64     `json:"score,omitempty"`
	Recoverable int64       `json:"recoverable"`
	Reason      find.Reason `json:"reason"`
	// Undecided is true when no file of the group is suggested: every keep is
	// then false and recoverable is 0.
	Undecided bool       `json:"undecided,omitempty"`
	Files     []jsonFile `json:"files"`
}

type jsonFile struct {
	Path       string           `json:"path"`
	Size       int64            `json:"size"`
	Media      find.Kind        `json:"media"`
	Keep       bool             `json:"keep"`
	Properties *find.Properties `json:"properties,omitempty"`
}

func writeJSON(w io.Writer, res find.Result) error {
	out := jsonReport{
		Roots: res.Roots, Walked: res.Walked, Images: res.Images, Recordings: res.Recordings,
		Videos: res.Videos, NotMedia: res.NotMedia, Hashed: res.Hashed, Skipped: res.Skipped,
		Groups: []jsonGroup{}, // [] and not null when nothing was found
	}
	for _, groups := range [][]find.Group{res.Exact, res.Near, res.Audio, res.Video} {
		for _, g := range groups {
			j := jsonGroup{
				Kind: g.Kind, Distance: g.Distance, Score: g.Score,
				Recoverable: g.Recoverable(), Reason: g.Reason, Undecided: g.Undecided(),
			}
			for i, f := range g.Files {
				j.Files = append(j.Files, jsonFile{
					Path: f.Path, Size: f.Size, Media: f.Media, Keep: i == 0 && !g.Undecided(), Properties: f.Properties,
				})
			}
			out.Groups = append(out.Groups, j)
		}
	}
	for _, e := range append(append([]error{}, res.WalkErrors...), res.ReadErrors...) {
		out.Errors = append(out.Errors, e.Error())
	}
	out.Incomplete = len(out.Errors) > 0
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(out)
}
