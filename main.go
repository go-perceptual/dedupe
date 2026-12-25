// dedupe finds duplicate and near-duplicate media and documents in a directory
// tree.
//
// It classifies every file by READING it, then runs five passes. The first
// finds files whose BYTES are identical, grouping by size and hashing only
// same-size candidates. Three more find files whose CONTENT is the same
// although their bytes are not — recompressed, resized, re-encoded, converted
// — PDQ for pictures, chroma for recordings, TMK+PDQF for video. The last,
// MinHash over the text, finds documents with alike text; those are reported
// apart and are never duplicates, since a word can change what one says.
//
// ⛔ It reports. It does not delete, move or link anything, and it takes no
// flag that would: the output is a list for a person to act on. A tool that
// removes files on the strength of a similarity threshold is a tool that
// removes the wrong file eventually, and the perceptual passes are HEURISTICS
// with documented false-positive modes.
package main

import (
	"fmt"
	"io"
	"math"
	"os"
	"strings"

	"github.com/go-perceptual/dedupe/find"
	"github.com/go-perceptual/pdq"
	"github.com/spf13/cobra"
)

// Group is what the report prints; it is the library's type.
type Group = find.Group

// osExit allows tests to override os.Exit.
var osExit = os.Exit

func main() {
	if err := RootCmd().Execute(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		osExit(1)
	}
}

// RootCmd returns the top-level command, exported so tests drive the wiring
// through SetArgs/SetOut/SetErr instead of spawning a process.
func RootCmd() *cobra.Command {
	var (
		threshold      int
		minQuality     int
		minSize        int64
		workers        int
		exactOnly      bool
		audioThreshold float64
		videoThreshold float64
		audioSeconds   int
		videoSeconds   int
		only           string

		documentThreshold, containmentThreshold float64
	)

	cmd := &cobra.Command{
		Use:   "dedupe [flags] <dir>...",
		Short: "Find duplicate and near-duplicate media and documents in a directory tree",
		Long: `Find duplicate and near-duplicate media and documents in a directory tree.

Every file is classified by READING it, never by its extension: a film saved
as .dat and a photograph renamed .thumb are exactly the copies this tool
exists to find.

Then five passes. The first reports files of ANY kind whose BYTES are identical.
Three others report files whose content is the same although their bytes
differ:

  pictures   PDQ Hamming distance — 0 is the same picture, 30 or less a
             confident match, unrelated pictures sit around 128
  recordings chroma score — 0.9 or more is the same recording
  video      TMK+PDQF score — 0.7 or more is the same video

The last one compares the TEXT of PDF, Word, Excel, PowerPoint and
OpenDocument files. ⛔ It never calls two documents duplicates: only identical
bytes make a document a duplicate. It lists documents with the same extracted
text, with similar text, and one inside another, shows the words that differ,
and names what a file holds that was not read (headers, comments, images,
formulas, notes). None of these is counted as recoverable, and no copy to keep
is proposed.

A document whose text cannot be compared is listed as NOT COMPARED with the
reason.

dedupe REPORTS. It never deletes, moves or links anything.`,
		Args:         cobra.MinimumNArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if threshold < 0 || threshold > 256 {
				return fmt.Errorf("--threshold must be between 0 and 256, got %d", threshold)
			}
			if minQuality < 0 || minQuality > 100 {
				return fmt.Errorf("--min-quality must be between 0 and 100, got %d", minQuality)
			}
			if audioThreshold < 0 || audioThreshold > 1 {
				return fmt.Errorf("--audio-threshold must be between 0 and 1, got %v", audioThreshold)
			}
			if videoThreshold < 0 || videoThreshold > 1 {
				return fmt.Errorf("--video-threshold must be between 0 and 1, got %v", videoThreshold)
			}
			if audioSeconds < 1 {
				return fmt.Errorf("--audio-seconds must be at least 1, got %d", audioSeconds)
			}
			if videoSeconds < 1 {
				return fmt.Errorf("--video-seconds must be at least 1, got %d", videoSeconds)
			}
			if !(documentThreshold > 0 && documentThreshold <= 1) {
				return fmt.Errorf("--document-threshold must be above 0 and at most 1, got %v", documentThreshold)
			}
			if !(containmentThreshold > 0 && containmentThreshold <= 1) {
				return fmt.Errorf("--containment-threshold must be above 0 and at most 1, got %v", containmentThreshold)
			}
			switch only {
			case "", "image", "audio", "video", "document":
			default:
				return fmt.Errorf("--only must be image, audio, video or document, got %q", only)
			}
			return run(cmd, args, find.Options{
				DocumentResemblance: documentThreshold,
				DocumentContainment: containmentThreshold,
				Threshold:           threshold,
				MinQuality:          pdq.Quality(minQuality),
				MinSize:             minSize,
				Workers:             workers,
				ExactOnly:           exactOnly,
				AudioThreshold:      audioThreshold,
				VideoThreshold:      videoThreshold,
				AudioSeconds:        audioSeconds,
				VideoSeconds:        videoSeconds,
				Only:                find.Kind(only),
			})
		},
	}

	// The flag defaults ARE the library's defaults: one place says them.
	d := find.DefaultOptions()
	f := cmd.Flags()
	f.IntVar(&threshold, "threshold", d.Threshold, "largest PDQ distance still called the same picture (0-256)")
	f.IntVar(&minQuality, "min-quality", int(d.MinQuality), "ignore images whose PDQ quality is below this (0-100)")
	f.Int64Var(&minSize, "min-size", d.MinSize, "ignore files smaller than this many bytes")
	f.IntVar(&workers, "workers", d.Workers, "parallel hashers (0 means one per CPU)")
	f.BoolVar(&exactOnly, "exact-only", d.ExactOnly, "report only byte-identical files, skipping every perceptual pass")
	f.Float64Var(&audioThreshold, "audio-threshold", d.AudioThreshold,
		"chroma score at or above which two recordings are the same (0-1)")
	f.Float64Var(&videoThreshold, "video-threshold", d.VideoThreshold,
		"TMK score at or above which two videos are the same (0-1)")
	f.IntVar(&audioSeconds, "audio-seconds", d.AudioSeconds,
		"compare at most this many seconds of each recording")
	f.IntVar(&videoSeconds, "video-seconds", d.VideoSeconds,
		"compare at most this many seconds of each video")
	f.Float64Var(&documentThreshold, "document-threshold", d.DocumentResemblance,
		"shingle resemblance at or above which two documents are listed as similar text, never as duplicates (0-1)")
	f.Float64Var(&containmentThreshold, "containment-threshold", d.DocumentContainment,
		"share of a document found in another at or above which it is reported as an extract (0-1)")
	f.StringVar(&only, "only", "", "run one content pass only: image, audio, video or document")
	return cmd
}

func run(cmd *cobra.Command, roots []string, o find.Options) error {
	w := cmd.OutOrStdout()

	res, err := find.Find(cmd.Context(), roots, o)
	if err != nil {
		return err
	}

	// ⛔ The volume read is printed beside the result. A scan that found
	// nothing and a scan that read nothing print the same list of groups, and
	// only this line tells them apart.
	fmt.Fprintf(w, "walked %d file(s) under %d root(s)\n", res.Walked, res.Roots)
	if res.Walked == 0 {
		reportErrors(w, res.WalkErrors, nil, 0)
		return nil
	}

	fmt.Fprintf(w, "classified by content: %d image(s), %d recording(s), %d video(s); %d not media\n",
		res.Images, res.Recordings, res.Videos, res.NotMedia)
	if n, ok := res.Hashed[find.KindImage]; ok {
		fmt.Fprintf(w, "hashed %d image(s)\n", n)
	}
	if n, ok := res.Hashed[find.KindAudio]; ok {
		fmt.Fprintf(w, "fingerprinted %d recording(s)\n", n)
	}
	if n, ok := res.Hashed[find.KindVideo]; ok {
		fmt.Fprintf(w, "hashed %d video(s) at level 1\n", n)
	}

	if n, ok := res.Hashed[find.KindDocument]; ok {
		fmt.Fprintf(w, "compared the text of %d document(s)\n", n)
	}

	report(w, res)
	reportErrors(w, res.WalkErrors, res.ReadErrors, res.Skipped)
	return nil
}

func report(w io.Writer, res find.Result) {
	var total int64

	section := func(title string, groups []Group, detail func(Group) string) {
		if len(groups) == 0 {
			return
		}
		fmt.Fprintf(w, "\n%s — %d group(s)\n", title, len(groups))
		for _, g := range groups {
			fmt.Fprintf(w, "  %s recoverable%s\n", bytesOf(g.Recoverable()), detail(g))
			for i, f := range g.Files {
				fmt.Fprintf(w, "    %s %s (%s)\n", keepOrDrop(i), f.Path, bytesOf(f.Size))
			}
			total += g.Recoverable()
		}
	}

	section("IDENTICAL BYTES", res.Exact, func(Group) string { return "" })
	section("SAME PICTURE, DIFFERENT BYTES", res.Near, func(g Group) string {
		return fmt.Sprintf(", widest distance %d", g.Distance)
	})
	section("SAME RECORDING, DIFFERENT BYTES", res.Audio, func(g Group) string {
		return fmt.Sprintf(", weakest pair %.4f", g.Score)
	})
	section("SAME VIDEO, DIFFERENT BYTES", res.Video, func(g Group) string {
		return fmt.Sprintf(", weakest pair %.4f", g.Score)
	})
	documentMatches(w, res)
	if len(res.NotCompared) > 0 {
		fmt.Fprintf(w, "\nNOT COMPARED by text (identical copies are still listed) — %d document(s)\n", len(res.NotCompared))
		for _, n := range res.NotCompared {
			fmt.Fprintf(w, "    %s: %s: %s\n", n.Path, n.Format, n.Reason)
		}
	}

	if len(res.Exact)+len(res.Near)+len(res.Audio)+len(res.Video) == 0 {
		nothingByContent := res.Images+res.Recordings+res.Videos == 0 && res.Hashed[find.KindDocument] == 0
		switch {
		case nothingByContent && len(res.ReadErrors)+len(res.WalkErrors) > 0:
			// A file that was not read is not a file that differs.
			fmt.Fprintln(w, "\nnothing was compared by content, and some files could not be read")
		case nothingByContent:
			fmt.Fprintln(w, "\nno identical files; nothing was compared by content")
		case len(res.NotCompared) > 0:
			fmt.Fprintln(w, "\nno duplicates found among what was compared")
		default:
			fmt.Fprintln(w, "\nno duplicates found")
		}
		return
	}
	fmt.Fprintf(w, "\n%s recoverable in total, keeping the largest of each group\n", bytesOf(total))
	fmt.Fprintln(w, "dedupe changes nothing on disk: this is a list to act on, not an action.")
}

// documentMatches lists what comparing the text of documents found. ⛔ None of
// it is a duplicate: no file is marked to keep or to drop, and nothing is
// counted as recoverable.
func documentMatches(w io.Writer, res find.Result) {
	unread := func(path string, parts []string) {
		if len(parts) > 0 {
			fmt.Fprintf(w, "      not read in %s: %s\n", path, strings.Join(parts, ", "))
		}
	}
	if len(res.SameText) > 0 {
		fmt.Fprintf(w, "\nSAME EXTRACTED TEXT, NOT duplicates (only the words were compared) — %d group(s)\n", len(res.SameText))
		for _, g := range res.SameText {
			for i, f := range g.Files {
				lead := "  "
				if i > 0 {
					lead = "    "
				}
				fmt.Fprintf(w, "%s%s (%s)\n", lead, f.Path, bytesOf(f.Size))
			}
			for i, f := range g.Files {
				unread(f.Path, g.Unread[i])
			}
		}
	}
	differences := func(p find.DocumentPair) {
		for _, c := range p.Changes {
			fmt.Fprintf(w, "      differs: %q / %q\n", c.A, c.B)
		}
		if p.MoreChanges > 0 {
			fmt.Fprintf(w, "      ... and %d more difference(s)\n", p.MoreChanges)
		}
		unread(p.A.Path, p.UnreadA)
		unread(p.B.Path, p.UnreadB)
	}
	omitted := func(n int) {
		if n > 0 {
			fmt.Fprintf(w, "  %d more pair(s) not listed\n", n)
		}
	}
	if len(res.Similar) > 0 {
		fmt.Fprintf(w, "\nSIMILAR TEXT, NOT duplicates — %d pair(s)\n", len(res.Similar))
		for _, p := range res.Similar {
			// Rounded down: 0.999 must not read as 1.00.
			fmt.Fprintf(w, "  resemblance %.2f\n    %s\n    %s\n", math.Floor(100*p.Resemblance)/100, p.A.Path, p.B.Path)
			differences(p)
		}
		omitted(res.SimilarOmitted)
	}
	if len(res.Contained) > 0 {
		fmt.Fprintf(w, "\nONE TEXT INSIDE ANOTHER (an extract or an earlier version), NOT duplicates — %d pair(s)\n", len(res.Contained))
		for _, p := range res.Contained {
			fmt.Fprintf(w, "  %.0f%% of %s\n    is in %s\n", math.Floor(100*p.Containment), p.A.Path, p.B.Path)
			differences(p)
		}
		omitted(res.ContainedOmitted)
	}
}

// keepOrDrop marks the member this tool would keep. It is advice, printed
// beside every path, never applied.
func keepOrDrop(i int) string {
	if i == 0 {
		return "keep "
	}
	return "  dup"
}

func reportErrors(w interface{ Write([]byte) (int, error) }, walkErrs, readErrs []error, skipped int) {
	if skipped > 0 {
		fmt.Fprintf(w, "\n%d image(s) skipped as too featureless to match on (raise or lower --min-quality)\n", skipped)
	}
	if n := len(walkErrs) + len(readErrs); n > 0 {
		fmt.Fprintf(w, "\n⛔ %d path(s) could not be read, so this report is INCOMPLETE:\n", n)
		shown := 0
		for _, e := range append(append([]error{}, walkErrs...), readErrs...) {
			if shown == 10 {
				fmt.Fprintf(w, "    ... and %d more\n", n-shown)
				break
			}
			fmt.Fprintf(w, "    %v\n", e)
			shown++
		}
	}
}

func bytesOf(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for n/div >= unit && exp < 4 {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "KMGTP"[exp])
}
