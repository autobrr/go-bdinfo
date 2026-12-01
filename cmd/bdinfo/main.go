// Copyright (c) 2026, s0up and the autobrr contributors.
// SPDX-License-Identifier: GPL-2.0-or-later

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/blang/semver"
	"github.com/creativeprojects/go-selfupdate"
	"github.com/spf13/cobra"

	"github.com/autobrr/go-bdinfo/internal/bdrom"
	"github.com/autobrr/go-bdinfo/internal/settings"
	"github.com/autobrr/go-bdinfo/internal/util"
	bdinfo "github.com/autobrr/go-bdinfo/pkg/bdinfo"
)

var version = "dev"

type rootOptions struct {
	path             string
	pathFlag         string
	playlists        []string
	reportPath       string
	reportFile       string
	filterShortValue int
	genDiag          bool
	extDiag          bool
	enableSSIF       bool
	filterLooping    bool
	filterShort      bool
	keepOrder        bool
	genSummary       bool
	includeNotes     bool
	groupByTime      bool
	forumsOnly       bool
	mainOnly         bool
	bigPlaylistOnly  bool
	summaryOnly      bool
	stdout           bool
	printToConsole   bool
	list             bool
	jsonOut          bool
	selfUpdate       bool
	progress         bool

	// Compatibility-only flags (accepted, currently no-op).
	displayChapterCount bool
	autoSaveReport      bool
	generateFrameData   bool
	useImagePrefix      bool
	imagePrefixValue    string
	isExecutedAsScript  bool
}

const helpBanner = "" +
	"                                                                                \n" +
	"██████╗ ██████╗ ██╗███╗   ██╗███████╗ ██████╗\n" +
	"██╔══██╗██╔══██╗██║████╗  ██║██╔════╝██╔═══██╗\n" +
	"██████╔╝██║  ██║██║██╔██╗ ██║█████╗  ██║   ██║\n" +
	"██╔══██╗██║  ██║██║██║╚██╗██║██╔══╝  ██║   ██║\n" +
	"██████╔╝██████╔╝██║██║ ╚████║██║     ╚██████╔╝\n" +
	"╚═════╝ ╚═════╝ ╚═╝╚═╝  ╚═══╝╚═╝      ╚═════╝"

const helpTemplate = helpBanner + `

{{with or .Long .Short}}{{. | trimTrailingWhitespaces}}

{{end}}{{if or .Runnable .HasSubCommands}}{{.UsageString}}{{end}}`

var rootCmd = newRootCmd()

func newRootCmd() *cobra.Command {
	opts := &rootOptions{}
	cmd := &cobra.Command{
		Use:           "bdinfo <path>",
		Short:         "Go rewrite of BDInfo.",
		Args:          cobra.MaximumNArgs(1),
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runRoot(cmd, args, opts)
		},
	}

	updateCmd := &cobra.Command{
		Use:   "update",
		Short: "Update bdinfo",
		Long:  "Update bdinfo to latest version (release builds only).",
		RunE: func(cmd *cobra.Command, args []string) error {
			return runSelfUpdate(cmd.Context())
		},
		DisableFlagsInUseLine: true,
	}

	versionCmd := &cobra.Command{
		Use:   "version",
		Short: "Print version information",
		RunE: func(cmd *cobra.Command, args []string) error {
			fmt.Fprintf(cmd.OutOrStdout(), "bdinfo version: %s\n", version)
			return nil
		},
		DisableFlagsInUseLine: true,
	}

	cmd.SetOut(os.Stdout)
	cmd.SetErr(os.Stderr)
	cmd.SetHelpTemplate(helpTemplate)

	// Official BDInfo compatibility: path as required flag. Positional arg still supported.
	cmd.Flags().StringVarP(&opts.pathFlag, "path", "p", "", "Required. The path to iso or bluray folder")
	cmd.Flags().StringArrayVar(&opts.playlists, "playlist", nil, "Process only the selected playlist(s), comma-separated or repeatable (e.g. 00001.mpls,00002.mpls)")
	cmd.Flags().StringVarP(&opts.reportPath, "reportpath", "r", "", "The folder where report will be saved (compat)")
	cmd.Flags().StringVarP(&opts.reportFile, "reportfilename", "o", "", "The report filename with extension (use - for stdout)")
	cmd.Flags().BoolVar(&opts.stdout, "stdout", false, "Write report to stdout")
	cmd.Flags().BoolVarP(&opts.genDiag, "generatestreamdiagnostics", "g", false, "Generate the stream diagnostics section")
	cmd.Flags().BoolVarP(&opts.extDiag, "extendedstreamdiagnostics", "e", false, "Enable extended video diagnostics (HEVC metadata)")
	cmd.Flags().BoolVarP(&opts.enableSSIF, "enablessif", "b", false, "Enable SSIF support (default on; use --enablessif=false to disable)")
	cmd.Flags().BoolVarP(&opts.displayChapterCount, "displaychaptercount", "c", false, "Enable chapter count (compat)")
	cmd.Flags().BoolVarP(&opts.autoSaveReport, "autosavereport", "a", false, "Auto save report (compat)")
	// No short flag: `-f` is already used by `--forumsonly` in this CLI.
	cmd.Flags().BoolVar(&opts.generateFrameData, "generateframedatafile", false, "Generate frame data file (compat)")
	cmd.Flags().BoolVarP(&opts.filterLooping, "filterloopingplaylists", "l", false, "Filter looping playlists (default on; use --filterloopingplaylists=false to disable)")
	cmd.Flags().BoolVarP(&opts.filterShort, "filtershortplaylist", "y", false, "Filter short playlists (default on; use --filtershortplaylist=false to disable)")
	cmd.Flags().IntVarP(&opts.filterShortValue, "filtershortplaylistvalue", "v", 20, "Short playlist length threshold in seconds")
	cmd.Flags().BoolVarP(&opts.useImagePrefix, "useimageprefix", "i", false, "Use image prefix (compat)")
	cmd.Flags().StringVarP(&opts.imagePrefixValue, "useimageprefixvalue", "x", "video-", "Image prefix (compat)")
	cmd.Flags().BoolVarP(&opts.keepOrder, "keepstreamorder", "k", false, "Keep stream order")
	cmd.Flags().BoolVarP(&opts.genSummary, "generatetextsummary", "m", false, "Generate quick summary block (default on; use --generatetextsummary=false to disable)")
	cmd.Flags().BoolVarP(&opts.includeNotes, "includeversionandnotes", "q", false, "Include version and scan notes (default on; use --includeversionandnotes=false to disable)")
	cmd.Flags().BoolVarP(&opts.groupByTime, "groupbytime", "j", false, "Group by time")
	cmd.Flags().BoolVarP(&opts.forumsOnly, "forumsonly", "f", false, "Output only the forums paste block")
	cmd.Flags().BoolVar(&opts.mainOnly, "main", false, "Output only the main playlist (likely what you want)")
	cmd.Flags().BoolVarP(&opts.bigPlaylistOnly, "printonlybigplaylist", "z", false, "Print report with only biggest playlist (compat)")
	cmd.Flags().BoolVarP(&opts.printToConsole, "printtoconsole", "w", false, "Print report to console (compat)")
	cmd.Flags().BoolVarP(&opts.summaryOnly, "summaryonly", "s", false, "Output only the quick summary block (likely what you want)")
	cmd.Flags().BoolVarP(&opts.isExecutedAsScript, "isexecutedasscript", "d", false, "Check if is executed as script (compat)")
	cmd.Flags().BoolVar(&opts.list, "list", false, "List discovered playlists without scanning M2TS streams (writes to stdout)")
	cmd.Flags().BoolVar(&opts.jsonOut, "json", false, "Output --list results as JSON (requires --list)")
	cmd.Flags().BoolVar(&opts.selfUpdate, "self-update", false, "Update bdinfo to latest version (release builds only)")
	cmd.Flags().BoolVar(&opts.selfUpdate, "update", false, "Update bdinfo to latest version (release builds only)")
	cmd.Flags().BoolVar(&opts.progress, "progress", false, "Print scan progress to stderr")

	cmd.AddCommand(updateCmd)
	cmd.AddCommand(versionCmd)
	return cmd
}

func main() {
	// Official BDInfo compatibility: allow bool flags with explicit values (e.g. `-m true`).
	// Cobra/pflag treats the trailing `true`/`false` as a positional arg, so rewrite into `--flag=value`.
	os.Args = append([]string{os.Args[0]}, normalizeArgs(os.Args[1:])...)

	if err := rootCmd.Execute(); err != nil {
		fmt.Fprintf(os.Stderr, "bdinfo: %s\n", err.Error())
		os.Exit(1)
	}
}

func normalizeArgs(args []string) []string {
	isBoolLit := func(s string) bool {
		switch strings.ToLower(s) {
		case "true", "false":
			return true
		default:
			return false
		}
	}

	// Map both short and long spellings to the long name we register.
	boolCanon := map[string]string{
		"-g": "--generatestreamdiagnostics", "--generatestreamdiagnostics": "--generatestreamdiagnostics",
		"-e": "--extendedstreamdiagnostics", "--extendedstreamdiagnostics": "--extendedstreamdiagnostics",
		"-b": "--enablessif", "--enablessif": "--enablessif",
		"-l": "--filterloopingplaylists", "--filterloopingplaylists": "--filterloopingplaylists",
		"-y": "--filtershortplaylist", "--filtershortplaylist": "--filtershortplaylist",
		"-k": "--keepstreamorder", "--keepstreamorder": "--keepstreamorder",
		"-m": "--generatetextsummary", "--generatetextsummary": "--generatetextsummary",
		"-q": "--includeversionandnotes", "--includeversionandnotes": "--includeversionandnotes",
		"-j": "--groupbytime", "--groupbytime": "--groupbytime",
		"-f": "--forumsonly", "--forumsonly": "--forumsonly",
		"-w": "--printtoconsole", "--printtoconsole": "--printtoconsole",
		"-z": "--printonlybigplaylist", "--printonlybigplaylist": "--printonlybigplaylist",
		"--main": "--main",
		"-s":     "--summaryonly", "--summaryonly": "--summaryonly",
		"--stdout":   "--stdout",
		"--list":     "--list",
		"--json":     "--json",
		"--progress": "--progress",
	}

	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		a := args[i]
		canon, ok := boolCanon[a]
		if ok && i+1 < len(args) && isBoolLit(args[i+1]) {
			out = append(out, canon+"="+strings.ToLower(args[i+1]))
			i++
			continue
		}
		out = append(out, a)
	}
	return out
}

func normalizePlaylistName(name string) string {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return ""
	}
	base := filepath.Base(trimmed)
	normalized := strings.ToUpper(base)
	if filepath.Ext(normalized) == "" {
		normalized += ".MPLS"
	}
	return normalized
}

func parsePlaylistArgs(raw []string) []string {
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, entry := range raw {
		for _, part := range strings.Split(entry, ",") {
			normalized := normalizePlaylistName(part)
			if normalized == "" {
				continue
			}
			if _, ok := seen[normalized]; ok {
				continue
			}
			seen[normalized] = struct{}{}
			out = append(out, normalized)
		}
	}
	return out
}

func filterROMToPlaylist(rom *bdrom.BDROM, playlistName string) error {
	return filterROMToPlaylists(rom, []string{playlistName})
}

func filterROMToPlaylists(rom *bdrom.BDROM, playlistNames []string) error {
	if rom == nil {
		return errors.New("rom is nil")
	}
	selected := parsePlaylistArgs(playlistNames)
	if len(selected) == 0 {
		return nil
	}

	filtered := make(map[string]*bdrom.PlaylistFile, len(selected))
	var missing []string
	for _, name := range selected {
		pl, ok := rom.PlaylistFiles[name]
		if !ok {
			missing = append(missing, name)
			continue
		}
		filtered[name] = pl
	}
	if len(missing) == 1 {
		return fmt.Errorf("playlist not found: %s", missing[0])
	}
	if len(missing) > 1 {
		return fmt.Errorf("playlists not found: %s", strings.Join(missing, ", "))
	}

	rom.PlaylistFiles = filtered
	rom.PlaylistOrder = selected
	return nil
}

func runRoot(cmd *cobra.Command, args []string, opts *rootOptions) error {
	if opts.selfUpdate {
		return runSelfUpdate(cmd.Context())
	}

	if opts.pathFlag != "" {
		opts.path = opts.pathFlag
	} else if len(args) > 0 {
		opts.path = args[0]
	}

	if opts.path == "" {
		if cmd.Flags().NFlag() == 0 {
			return cmd.Help()
		}
		return errors.New("path is required")
	}

	cwd, _ := os.Getwd()
	s := settings.Default(cwd)

	flags := cmd.Flags()
	if err := validateListFlags(flags, opts.list, opts.jsonOut); err != nil {
		return err
	}
	if flags.Changed("generatestreamdiagnostics") {
		s.GenerateStreamDiagnostics = opts.genDiag
	}
	if flags.Changed("extendedstreamdiagnostics") {
		s.ExtendedStreamDiagnostics = opts.extDiag
	}
	if flags.Changed("enablessif") {
		s.EnableSSIF = opts.enableSSIF
	}
	if flags.Changed("filterloopingplaylists") {
		s.FilterLoopingPlaylists = opts.filterLooping
	}
	if flags.Changed("filtershortplaylist") {
		s.FilterShortPlaylists = opts.filterShort
	}
	s.FilterShortPlaylistsVal = opts.filterShortValue
	if flags.Changed("keepstreamorder") {
		s.KeepStreamOrder = opts.keepOrder
	}
	if flags.Changed("generatetextsummary") {
		s.GenerateTextSummary = opts.genSummary
	}
	if opts.reportFile != "" {
		s.ReportFileName = opts.reportFile
	}
	if opts.stdout {
		s.ReportFileName = "-"
	}
	if flags.Changed("printtoconsole") && opts.printToConsole {
		s.ReportFileName = "-"
	}
	if flags.Changed("reportpath") && opts.reportPath != "" && s.ReportFileName != "-" {
		// BDInfo compatibility: report path overrides the folder where report is saved.
		if !filepath.IsAbs(s.ReportFileName) {
			s.ReportFileName = filepath.Join(opts.reportPath, filepath.Base(s.ReportFileName))
		}
	}
	if flags.Changed("includeversionandnotes") {
		s.IncludeVersionAndNotes = opts.includeNotes
	}
	if flags.Changed("groupbytime") {
		s.GroupByTime = opts.groupByTime
	}
	if flags.Changed("forumsonly") {
		s.ForumsOnly = opts.forumsOnly
	}
	if flags.Changed("playlist") {
		selected := parsePlaylistArgs(opts.playlists)
		if len(selected) == 0 {
			return errors.New("--playlist requires at least one playlist name")
		}
		s.PlaylistsOnly = selected
		if len(selected) == 1 {
			s.PlaylistOnly = selected[0]
		}
	}
	if flags.Changed("main") {
		s.MainPlaylistOnly = opts.mainOnly
	}
	if flags.Changed("printonlybigplaylist") {
		s.BigPlaylistOnly = opts.bigPlaylistOnly
	}
	if s.PlaylistOnly != "" || len(s.PlaylistsOnly) > 0 {
		s.MainPlaylistOnly = false
		s.BigPlaylistOnly = false
	}
	if flags.Changed("summaryonly") {
		s.SummaryOnly = opts.summaryOnly
		if s.SummaryOnly {
			s.GenerateTextSummary = true
		}
	}

	out := cmd.OutOrStdout()
	errOut := cmd.ErrOrStderr()
	if opts.list {
		return runList(cmd.Context(), opts.path, s, opts.jsonOut, opts.progress, out, errOut)
	}
	if err := runForPath(cmd.Context(), opts.path, s, opts.progress, out, errOut); err != nil {
		return err
	}
	if s.ReportFileName == "-" {
		fmt.Fprintln(errOut, "Scan complete.")
	} else {
		fmt.Fprintln(out, "Scan complete.")
	}
	return nil
}

func runSelfUpdate(ctx context.Context) error {
	if version == "" || version == "dev" {
		return errors.New("self-update is only available in release builds")
	}

	if _, err := semver.ParseTolerant(version); err != nil {
		return fmt.Errorf("could not parse version: %w", err)
	}

	latest, found, err := selfupdate.DetectLatest(ctx, selfupdate.ParseSlug("autobrr/go-bdinfo"))
	if err != nil {
		return fmt.Errorf("error occurred while detecting version: %w", err)
	}
	if !found {
		return fmt.Errorf("latest version for %s/%s could not be found from github repository", "autobrr/go-bdinfo", version)
	}

	if latest.LessOrEqual(version) {
		fmt.Printf("Current binary is the latest version: %s\n", version)
		return nil
	}

	exe, err := selfupdate.ExecutablePath()
	if err != nil {
		return fmt.Errorf("could not locate executable path: %w", err)
	}

	if err := selfupdate.UpdateTo(ctx, latest.AssetURL, latest.AssetName, exe); err != nil {
		return fmt.Errorf("error occurred while updating binary: %w", err)
	}

	fmt.Printf("Successfully updated to version: %s\n", latest.Version())
	return nil
}

func runForPath(ctx context.Context, path string, settings settings.Settings, progress bool, out io.Writer, errOut io.Writer) error {
	lower := strings.ToLower(path)
	if strings.HasSuffix(lower, ".iso") {
		reportPath, err := scanAndReport(ctx, path, settings, progress, out, errOut)
		if err != nil {
			return err
		}
		if reportPath != "-" {
			fmt.Fprintf(out, "Report written: %s\n", reportPath)
		}
		return nil
	}

	bdmvDirs := []string{}
	_ = filepath.WalkDir(path, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() && strings.EqualFold(d.Name(), "BDMV") {
			bdmvDirs = append(bdmvDirs, p)
			return filepath.SkipDir
		}
		return nil
	})
	isIsoLevel := false
	isoFiles := []string{}
	if len(bdmvDirs) == 0 {
		_ = filepath.WalkDir(path, func(p string, d os.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if !d.IsDir() && strings.HasSuffix(strings.ToLower(p), ".iso") {
				isoFiles = append(isoFiles, p)
			}
			return nil
		})
		if len(isoFiles) > 0 {
			isIsoLevel = true
			bdmvDirs = isoFiles
		}
	}

	if len(bdmvDirs) > 1 || isIsoLevel {
		stdout := settings.ReportFileName == "-"
		oldReport := settings.ReportFileName
		if stdout {
			oldReport = ""
		}
		reports := []string{}
		for _, sub := range bdmvDirs {
			target := sub
			if !isIsoLevel {
				target = filepath.Dir(sub)
			}
			if oldReport != "" {
				parent := filepath.Dir(target)
				if isIsoLevel {
					settings.ReportFileName = filepath.Join(parent, strings.TrimSuffix(filepath.Base(target), filepath.Ext(target))) + "." + strings.TrimPrefix(filepath.Ext(oldReport), ".")
				} else {
					settings.ReportFileName = filepath.Join(parent, filepath.Base(target)) + "." + strings.TrimPrefix(filepath.Ext(oldReport), ".")
				}
				reports = append(reports, settings.ReportFileName)
			}
			reportPath, err := scanAndReport(ctx, target, settings, progress, out, errOut)
			if err != nil {
				return err
			}
			if oldReport == "" && reportPath != "-" {
				fmt.Fprintf(out, "Report written: %s\n", reportPath)
			}
		}
		if oldReport != "" && len(reports) > 0 {
			if len(reports) == 1 {
				_ = os.Rename(reports[0], oldReport)
				fmt.Fprintf(out, "Report written: %s\n", oldReport)
				return nil
			}
			combined, err := os.Create(oldReport)
			if err != nil {
				return err
			}
			defer combined.Close()
			for _, reportFile := range reports {
				data, err := os.ReadFile(reportFile)
				if err != nil {
					continue
				}
				combined.Write(data)
				combined.WriteString("\n\n\n\n\n")
				_ = os.Remove(reportFile)
			}
			fmt.Fprintf(out, "Report written: %s\n", oldReport)
			return nil
		}
		return nil
	}

	reportPath, err := scanAndReport(ctx, path, settings, progress, out, errOut)
	if err != nil {
		return err
	}
	if reportPath != "-" {
		fmt.Fprintf(out, "Report written: %s\n", reportPath)
	}
	return nil
}

func scanAndReport(ctx context.Context, path string, settings settings.Settings, progress bool, out io.Writer, errOut io.Writer) (string, error) {
	start := time.Now()
	var progressPrinter *scanProgressPrinter
	if progress {
		fmt.Fprintf(errOut, "Scanning: %s\n", path)
		progressPrinter = newScanProgressPrinter(errOut)
	}

	result, err := bdinfo.Run(ctx, bdinfo.Options{
		Path:     path,
		Settings: toLibrarySettings(settings),
		OnProgress: func(event bdinfo.ProgressEvent) {
			if !progress {
				return
			}
			switch event.Stage {
			case bdinfo.StageDiscovered:
				fmt.Fprintf(errOut, "Found %d playlists, %d clip infos, %d streams\n", event.Playlists, event.ClipInfos, event.Streams)
			case bdinfo.StageClipInfo, bdinfo.StagePlaylist, bdinfo.StageInitialize, bdinfo.StageStream, bdinfo.StageScanComplete:
				if progressPrinter != nil {
					progressPrinter.Update(scanProgressFromEvent(event))
				}
			}
		},
	})
	if err != nil {
		return "", err
	}

	if err := writeReport(result.ReportPath, result.Report, out); err != nil {
		return "", err
	}

	if progress {
		if progressPrinter != nil {
			progressPrinter.Finish()
		}
		fmt.Fprintf(errOut, "Scan complete in %s\n", time.Since(start).Round(time.Millisecond))
	}

	return result.ReportPath, nil
}

func scanProgressFromEvent(event bdinfo.ProgressEvent) bdrom.ScanProgress {
	stage := bdrom.ScanStageComplete
	switch event.Stage {
	case bdinfo.StageClipInfo:
		stage = bdrom.ScanStageClipInfo
	case bdinfo.StagePlaylist:
		stage = bdrom.ScanStagePlaylist
	case bdinfo.StageInitialize:
		stage = bdrom.ScanStageInitialize
	case bdinfo.StageStream:
		stage = bdrom.ScanStageStream
	case bdinfo.StageScanComplete:
		stage = bdrom.ScanStageComplete
	}
	return bdrom.ScanProgress{
		Stage:          stage,
		Completed:      event.Completed,
		Total:          event.Total,
		ProcessedBytes: event.ProcessedBytes,
		TotalBytes:     event.TotalBytes,
	}
}

func toLibrarySettings(s settings.Settings) bdinfo.Settings {
	return bdinfo.Settings{
		GenerateStreamDiagnostics: s.GenerateStreamDiagnostics,
		ExtendedStreamDiagnostics: s.ExtendedStreamDiagnostics,
		EnableSSIF:                s.EnableSSIF,
		BigPlaylistOnly:           s.BigPlaylistOnly,
		FilterLoopingPlaylists:    s.FilterLoopingPlaylists,
		FilterShortPlaylists:      s.FilterShortPlaylists,
		FilterShortPlaylistsVal:   s.FilterShortPlaylistsVal,
		KeepStreamOrder:           s.KeepStreamOrder,
		GenerateTextSummary:       s.GenerateTextSummary,
		ReportFileName:            s.ReportFileName,
		IncludeVersionAndNotes:    s.IncludeVersionAndNotes,
		GroupByTime:               s.GroupByTime,
		ForumsOnly:                s.ForumsOnly,
		PlaylistOnly:              s.PlaylistOnly,
		PlaylistsOnly:             slices.Clone(s.PlaylistsOnly),
		MainPlaylistOnly:          s.MainPlaylistOnly,
		SummaryOnly:               s.SummaryOnly,
	}
}

func writeReport(reportPath string, output string, out io.Writer) error {
	if reportPath == "-" {
		_, err := io.WriteString(out, output)
		return err
	}

	if _, err := os.Stat(reportPath); err == nil {
		backup := fmt.Sprintf("%s.%d", reportPath, time.Now().Unix())
		_ = os.Rename(reportPath, backup)
	}

	return os.WriteFile(reportPath, []byte(output), 0o644)
}

type scanProgressPrinter struct {
	mu             sync.Mutex
	out            io.Writer
	lastStage      bdrom.ScanProgressStage
	lastStreamEmit time.Time
	streamStart    time.Time
	lastStreamAt   time.Time
	lastStreamByte uint64
	streamRateBps  float64
	lastLineLen    int
}

func newScanProgressPrinter(out io.Writer) *scanProgressPrinter {
	return &scanProgressPrinter{out: out}
}

func (p *scanProgressPrinter) Finish() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.lastLineLen > 0 {
		fmt.Fprintln(p.out)
		p.lastLineLen = 0
	}
}

func (p *scanProgressPrinter) Update(update bdrom.ScanProgress) {
	p.mu.Lock()
	defer p.mu.Unlock()

	now := time.Now()
	stageChanged := update.Stage != p.lastStage
	if update.Stage == bdrom.ScanStageStream && p.streamStart.IsZero() {
		p.streamStart = now
		p.lastStreamAt = now
		p.lastStreamByte = update.ProcessedBytes
	}
	if stageChanged {
		if p.lastLineLen > 0 {
			fmt.Fprintln(p.out)
		}
		p.lastStage = update.Stage
	}

	force := stageChanged || (update.Total > 0 && update.Completed >= update.Total) || update.Stage == bdrom.ScanStageComplete
	if update.Stage == bdrom.ScanStageStream && !force && !p.lastStreamEmit.IsZero() && now.Sub(p.lastStreamEmit) < 250*time.Millisecond {
		return
	}

	line := p.buildLine(update, now)
	if line == "" {
		return
	}
	padding := ""
	if p.lastLineLen > len(line) {
		padding = strings.Repeat(" ", p.lastLineLen-len(line))
	}
	fmt.Fprintf(p.out, "\r%s%s", line, padding)
	p.lastLineLen = len(line)
	if update.Stage == bdrom.ScanStageStream {
		if !p.lastStreamAt.IsZero() {
			deltaT := now.Sub(p.lastStreamAt).Seconds()
			if deltaT > 0 {
				deltaB := float64(update.ProcessedBytes - p.lastStreamByte)
				if deltaB >= 0 {
					inst := deltaB / deltaT
					if p.streamRateBps <= 0 {
						p.streamRateBps = inst
					} else {
						p.streamRateBps = (p.streamRateBps * 0.6) + (inst * 0.4)
					}
				}
			}
		}
		p.lastStreamAt = now
		p.lastStreamByte = update.ProcessedBytes
		p.lastStreamEmit = now
	}
}

func (p *scanProgressPrinter) buildLine(update bdrom.ScanProgress, now time.Time) string {
	switch update.Stage {
	case bdrom.ScanStageClipInfo:
		return fmt.Sprintf("Clip info: %s (%d/%d)", formatPercent(update.Completed, update.Total), update.Completed, update.Total)
	case bdrom.ScanStagePlaylist:
		return fmt.Sprintf("Playlists: %s (%d/%d)", formatPercent(update.Completed, update.Total), update.Completed, update.Total)
	case bdrom.ScanStageInitialize:
		return fmt.Sprintf("Initialize: %s (%d/%d)", formatPercent(update.Completed, update.Total), update.Completed, update.Total)
	case bdrom.ScanStageStream:
		eta := "--:--"
		readSpeed := "--"
		if p.streamRateBps > 0 {
			readSpeed = formatReadSpeed(p.streamRateBps)
		}
		if update.TotalBytes > 0 && update.ProcessedBytes > 0 && update.ProcessedBytes < update.TotalBytes {
			elapsed := now.Sub(p.streamStart).Seconds()
			if elapsed > 0 {
				// ETA uses overall average throughput to reduce jitter from short-term read-rate swings.
				rate := float64(update.ProcessedBytes) / elapsed
				if rate > 0 {
					remaining := float64(update.TotalBytes - update.ProcessedBytes)
					eta = formatETA(time.Duration(math.Round((remaining / rate) * float64(time.Second))))
				}
			}
		}
		return fmt.Sprintf(
			"Stream scan: %s (%s / %s, files %d/%d, read %s, ETA %s)",
			formatBytePercent(update.ProcessedBytes, update.TotalBytes),
			util.FormatFileSize(float64(update.ProcessedBytes), true),
			util.FormatFileSize(float64(update.TotalBytes), true),
			update.Completed,
			update.Total,
			readSpeed,
			eta,
		)
	case bdrom.ScanStageComplete:
		return "Scan stages complete: 100%"
	default:
		return ""
	}
}

func formatPercent(completed int, total int) string {
	if total <= 0 {
		return "100.0%"
	}
	pct := (float64(completed) / float64(total)) * 100
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	return fmt.Sprintf("%.1f%%", pct)
}

func formatBytePercent(processed uint64, total uint64) string {
	if total == 0 {
		return "100.0%"
	}
	pct := (float64(processed) / float64(total)) * 100
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	return fmt.Sprintf("%.1f%%", pct)
}

func formatETA(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	totalSeconds := int(d.Round(time.Second).Seconds())
	hours := totalSeconds / 3600
	minutes := (totalSeconds % 3600) / 60
	seconds := totalSeconds % 60
	if hours > 0 {
		return fmt.Sprintf("%d:%02d:%02d", hours, minutes, seconds)
	}
	return fmt.Sprintf("%02d:%02d", minutes, seconds)
}

func formatReadSpeed(bytesPerSecond float64) string {
	if bytesPerSecond <= 0 {
		return "--"
	}
	return fmt.Sprintf("%s/s", util.FormatFileSize(bytesPerSecond, true))
}
