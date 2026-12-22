package main

// Printing a browser session's page (ADR-20261208072512): `gregale sandbox
// browser pdf` prints the active tab to a PDF in the session's workspace
// and downloads the copy Gregale keeps; `gregale sandbox browser
// screenshot` downloads the viewport, or with --full-page the whole page, as
// a JPEG.

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	sandboxBrowserPDFUsage = "usage: gregale sandbox browser pdf generate <sandbox-id> [--output FILE|-] [--path PATH] [--format F] " +
		"[--width L --height L] [--landscape] [--scale N] [--print-background] [--page-ranges R] [--margin L[,L[,L[,L]]]] " +
		"[--display-header-footer] [--header-template HTML] [--footer-template HTML] [--prefer-css-page-size] [--outline] [--tagged]"
	sandboxBrowserScreenshotUsage = "usage: gregale sandbox browser screenshot capture <sandbox-id> [--full-page] [--output FILE|-]"
)

func cmdSandboxBrowserPDF(args []string) int {
	flags, positional := splitArgsForFlags(args, "landscape", "print-background", "display-header-footer", "prefer-css-page-size",
		"outline", "tagged")
	fs := newFlagSet("sandbox browser pdf", flag.ContinueOnError)
	output := fs.String("output", "", "download the PDF to this file, - for stdout; the workspace file's name by default")
	var p api.SandboxBrowserPDF
	fs.StringVar(&p.Path, "path", "", "where to write it in the session, under /workspace (default "+api.SandboxBrowserPDFDefaultPath+")")
	fs.StringVar(&p.Format, "format", "", "paper format: "+strings.Join(api.SandboxBrowserPDFFormats, ", ")+" (default Letter)")
	fs.StringVar(&p.Width, "width", "", "paper width as a CSS length such as 8.5in or 210mm, with --height")
	fs.StringVar(&p.Height, "height", "", "paper height as a CSS length, with --width")
	fs.BoolVar(&p.Landscape, "landscape", false, "landscape paper")
	scale := fs.String("scale", "", "rendering scale, 0.1 to 2 (default 1)")
	fs.BoolVar(&p.PrintBackground, "print-background", false, "print background colours and images")
	fs.StringVar(&p.PageRanges, "page-ranges", "", "pages to print, such as 1-5,8,11-13 (default all)")
	margin := fs.String("margin", "", "margins as CSS lengths: all sides, or top,right,bottom,left as CSS shorthand")
	fs.BoolVar(&p.DisplayHeaderFooter, "display-header-footer", false, "print the header and footer templates")
	fs.StringVar(&p.HeaderTemplate, "header-template", "", "the header's HTML; class date, title, url, pageNumber or totalPages is filled in")
	fs.StringVar(&p.FooterTemplate, "footer-template", "", "the footer's HTML, as --header-template")
	fs.BoolVar(&p.PreferCSSPageSize, "prefer-css-page-size", false, "the page's CSS @page size wins over --format and --width/--height")
	fs.BoolVar(&p.Outline, "outline", false, "add bookmarks from the headings")
	fs.BoolVar(&p.Tagged, "tagged", false, "write an accessible (tagged) PDF")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) != 1 {
		PrintUsage(os.Stderr, sandboxBrowserPDFUsage, "sandbox-browser")
		return 1
	}
	if refuseJSONWithStdoutFile(*output) {
		return 1
	}
	if err := pdfFlagValues(&p, *scale, *margin); err != nil {
		printCommandValidation(os.Stderr, "%v\n", err)
		return 1
	}
	if problem := api.ValidateSandboxBrowserPDF(api.SandboxBrowserActionPDF, &p); problem != "" {
		printCommandValidation(os.Stderr, "%s\n", problem)
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	return printSandboxPDF(context.Background(), client, positional[0], p, *output)
}

// pdfFlagValues sets p's scale and margins from their flags.
func pdfFlagValues(p *api.SandboxBrowserPDF, scale, margin string) error {
	if scale != "" {
		v, err := strconv.ParseFloat(scale, 64)
		if err != nil {
			return errors.New("--scale must be a number from 0.1 to 2")
		}
		p.Scale = v
	}
	if margin == "" {
		return nil
	}
	sides := strings.Split(margin, ",")
	for i := range sides {
		sides[i] = strings.TrimSpace(sides[i])
	}
	// CSS shorthand: all; vertical,horizontal; top,horizontal,bottom; or
	// top,right,bottom,left.
	switch len(sides) {
	case 1:
		p.Margin = &api.SandboxBrowserPDFMargin{Top: sides[0], Right: sides[0], Bottom: sides[0], Left: sides[0]}
	case 2:
		p.Margin = &api.SandboxBrowserPDFMargin{Top: sides[0], Right: sides[1], Bottom: sides[0], Left: sides[1]}
	case 3:
		p.Margin = &api.SandboxBrowserPDFMargin{Top: sides[0], Right: sides[1], Bottom: sides[2], Left: sides[1]}
	case 4:
		p.Margin = &api.SandboxBrowserPDFMargin{Top: sides[0], Right: sides[1], Bottom: sides[2], Left: sides[3]}
	default:
		return errors.New("--margin takes one to four CSS lengths, comma separated")
	}
	return nil
}

// printSandboxPDF runs the pdf action and downloads the kept copy to output.
func printSandboxPDF(ctx context.Context, client *api.Client, id string, p api.SandboxBrowserPDF, output string) int {
	res, err := sandboxActionEnd(ctx, client, id, api.SandboxActionRequest{Kind: api.SandboxBrowserActionPDF, PDF: &p})
	if err != nil {
		return printErr("Could not print the page", err)
	}
	var written api.SandboxBrowserPDFWritten
	if err := json.Unmarshal(res.Result, &written); err != nil {
		return printErr("Could not print the page", fmt.Errorf("the browser answered an unreadable result: %w", err))
	}
	if output == "" {
		output = path.Base(written.Path)
	}
	if res.PDFURL == "" {
		_, _ = fmt.Fprintf(os.Stderr, "Printed %s (%d bytes) in the session's workspace, but Gregale could not keep a copy to "+
			"download; read it through the session's files API.\n", written.Path, written.Bytes)
		return 1
	}
	if err := downloadToFile(output, func(w io.Writer) error {
		_, err := client.DownloadSandboxActionPDF(ctx, id, res.Seq, w)
		return err
	}); err != nil {
		return printErr("Could not download the PDF", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(map[string]any{"sandbox_id": id, "seq": res.Seq, "path": written.Path, "bytes": written.Bytes,
			"pdf_url": res.PDFURL, "output": output}))
	}
	if output != "-" {
		PrintOK(osStdout, "Printed %s (%d bytes) in %s and downloaded it to %s", written.Path, written.Bytes, id, output)
	}
	return 0
}

func cmdSandboxBrowserScreenshot(args []string) int {
	flags, positional := splitArgsForFlags(args, "full-page")
	fs := newFlagSet("sandbox browser screenshot", flag.ContinueOnError)
	fullPage := fs.Bool("full-page", false, fmt.Sprintf("the whole page, not the viewport (each side at most %d px)", api.SandboxScreenshotFullPageMaxPx))
	output := fs.String("output", "", "write the JPEG to this file, - for stdout (default screenshot-SEQ.jpg)")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) != 1 {
		PrintUsage(os.Stderr, sandboxBrowserScreenshotUsage, "sandbox-browser")
		return 1
	}
	if refuseJSONWithStdoutFile(*output) {
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, id := context.Background(), positional[0]
	res, err := sandboxActionEnd(ctx, client, id, api.SandboxActionRequest{Kind: "snapshot", Screenshot: true, FullPage: *fullPage})
	if err != nil {
		return printErr("Could not take the screenshot", err)
	}
	var snap struct {
		Clipped  bool `json:"screenshot_clipped"`
		TooLarge bool `json:"screenshot_too_large"`
		Withheld bool `json:"screenshot_withheld"`
	}
	_ = json.Unmarshal(res.Result, &snap)
	if res.ScreenshotURL == "" {
		why := "the page could not be captured"
		if snap.TooLarge {
			why = fmt.Sprintf("the page's image is over %d MiB; take the viewport instead", api.SandboxScreenshotMaxBytes>>20)
		}
		if snap.Withheld {
			why = "card details on the page could not be covered; try again once the page has settled"
		}
		return printErr("Could not take the screenshot", errors.New(why))
	}
	data, err := client.SandboxActionScreenshot(ctx, id, res.Seq)
	if err != nil {
		return printErr("Could not download the screenshot", err)
	}
	if *output == "" {
		*output = "screenshot-" + strconv.Itoa(res.Seq) + ".jpg"
	}
	if err := downloadToFile(*output, func(w io.Writer) error { _, err := w.Write(data); return err }); err != nil {
		return printErr("Could not write the screenshot", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(map[string]any{"sandbox_id": id, "seq": res.Seq, "bytes": len(data), "clipped": snap.Clipped,
			"screenshot_url": res.ScreenshotURL, "output": *output}))
	}
	if *output != "-" {
		PrintOK(osStdout, "Saved %s (%d bytes)", *output, len(data))
	}
	if snap.Clipped {
		_, _ = fmt.Fprintf(os.Stderr, "The page is larger than %d px on a side; the image is its top-left part.\n", api.SandboxScreenshotFullPageMaxPx)
	}
	return 0
}

// refuseJSONWithStdoutFile refuses --json with --output -: the file and
// the JSON summary would share stdout.
func refuseJSONWithStdoutFile(output string) bool {
	if jsonOutput && output == "-" {
		printCommandValidation(os.Stderr, "--output - writes the file to stdout, which --json also writes to; give --output a file name\n")
		return true
	}
	return false
}

// sandboxActionEnd records an action and waits for it to end with exit 0.
func sandboxActionEnd(ctx context.Context, client *api.Client, id string, req api.SandboxActionRequest) (api.SandboxActionResult, error) {
	accepted, err := client.CreateSandboxAction(ctx, id, req)
	if err != nil {
		return api.SandboxActionResult{}, err
	}
	for {
		res, err := client.GetSandboxAction(ctx, id, accepted.Seq, sandboxCaptureActionPoll)
		if err != nil {
			return res, err
		}
		if res.State != "done" {
			if err := ctx.Err(); err != nil {
				return res, err
			}
			continue
		}
		switch {
		case res.ExitCode == nil:
			return res, errors.New(nonEmptyText(strings.TrimSpace(res.Output), "the action did not run"))
		case *res.ExitCode != 0:
			return res, errors.New(nonEmptyText(strings.TrimSpace(res.Output), fmt.Sprintf("the action exited %d", *res.ExitCode)))
		}
		return res, nil
	}
}

// downloadToFile runs write into output, or stdout for "-"; a file is
// written whole or not at all.
func downloadToFile(output string, write func(io.Writer) error) error {
	if output == "-" {
		return write(osStdout)
	}
	tmp, err := os.CreateTemp(filepath.Dir(output), ".gregale-download-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if err := write(tmp); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), output)
}
