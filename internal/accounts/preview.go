package accounts

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"driveshift/internal/adapters/googledrive"
)

const (
	defaultPreviewMaxBytes    = 25 << 20 // images/text/downloads/exports (FR4 §3.6)
	defaultPreviewPDFMaxBytes = 100 << 20
)

// PreviewStream is an authorised preview ready to write to the client.
// Body must be closed by the caller; for text previews it is the capped
// in-memory slice, for media/export it streams from Google (no buffering).
type PreviewStream struct {
	StatusCode    int
	ContentType   string
	ContentLength int64 // -1 = unknown (handler omits the header)
	ContentRange  string
	AcceptRanges  bool
	Inline        bool
	Truncated     bool
	Filename      string
	MimeType      string // effective served mime (disposition fallback extension)
	Body          io.ReadCloser
}

type previewKind int

const (
	previewText previewKind = iota
	previewStream
	previewDownload
)

// exportAllowlist (FR4 §3.6): exportMimeType is validated against the source
// file's native type before any upstream export call; default is PDF.
var exportAllowlist = map[string][]string{
	"application/vnd.google-apps.document": {
		"application/pdf",
		"text/plain",
		"application/vnd.openxmlformats-officedocument.wordprocessingml.document",
	},
	"application/vnd.google-apps.spreadsheet": {
		"application/pdf",
		"text/csv",
		"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
	},
	"application/vnd.google-apps.presentation": {
		"application/pdf",
		"text/plain",
		"application/vnd.openxmlformats-officedocument.presentationml.presentation",
	},
}

func (s *Service) previewCap() int64 {
	if s.PreviewMaxBytes > 0 {
		return s.PreviewMaxBytes
	}
	return defaultPreviewMaxBytes
}

func (s *Service) pdfCap() int64 {
	if s.PreviewPDFMaxBytes > 0 {
		return s.PreviewPDFMaxBytes
	}
	return defaultPreviewPDFMaxBytes
}

func isTextMime(mime string) bool {
	return strings.HasPrefix(mime, "text/") || mime == "application/json"
}

func isInlineSafeStreamMime(mime string) bool {
	if mime == "application/pdf" || strings.HasPrefix(mime, "video/") || strings.HasPrefix(mime, "audio/") {
		return true
	}
	// Images stream inline, except SVG (scriptable when navigated to directly).
	return strings.HasPrefix(mime, "image/") && mime != "image/svg+xml"
}

// intersectRange rewrites a single client Range so it never widens the
// server-side cap (FR4 §3.6/E8): the end is clamped to limit-1, a start at
// or beyond the cap (or file size) is unsatisfiable. Suffix ranges resolve
// against the known file size; with unknown size they pass through and the
// bounded copy still enforces the cap. Multi-range requests are rejected.
func intersectRange(hdr string, size, limit int64) (string, error) {
	if !strings.HasPrefix(hdr, "bytes=") {
		return "", ErrRangeNotSatisfiable
	}
	spec := strings.TrimSpace(strings.TrimPrefix(hdr, "bytes="))
	if spec == "" || strings.Contains(spec, ",") {
		return "", ErrRangeNotSatisfiable
	}
	parts := strings.SplitN(spec, "-", 2)
	if len(parts) != 2 {
		return "", ErrRangeNotSatisfiable
	}
	parse := func(v string) (int64, bool) {
		n, err := strconv.ParseInt(v, 10, 64)
		return n, err == nil && n >= 0
	}
	if parts[0] == "" { // suffix: last N bytes
		n, ok := parse(parts[1])
		if !ok || n == 0 {
			return "", ErrRangeNotSatisfiable
		}
		if size < 0 {
			return hdr, nil
		}
		start := size - n
		if start < 0 {
			start = 0
		}
		end := size - 1
		if start > limit-1 {
			return "", ErrRangeNotSatisfiable
		}
		if end > limit-1 {
			end = limit - 1
		}
		return fmt.Sprintf("bytes=%d-%d", start, end), nil
	}
	start, ok := parse(parts[0])
	if !ok {
		return "", ErrRangeNotSatisfiable
	}
	endGiven := parts[1] != ""
	var end int64
	if endGiven {
		var okEnd bool
		end, okEnd = parse(parts[1])
		if !okEnd || end < start {
			return "", ErrRangeNotSatisfiable
		}
	}
	if size >= 0 {
		if start >= size {
			return "", ErrRangeNotSatisfiable
		}
		if !endGiven {
			end = size - 1
		}
	}
	if start > limit-1 {
		return "", ErrRangeNotSatisfiable
	}
	if !endGiven && size < 0 {
		return fmt.Sprintf("bytes=%d-", start), nil
	}
	if end > limit-1 {
		end = limit - 1
	}
	return fmt.Sprintf("bytes=%d-%d", start, end), nil
}

type limitedReadCloser struct {
	io.Reader
	io.Closer
}

// Preview authorises and opens a preview stream (FR4 §3.6): ownership +
// metadata (existing, non-trashed) complete before any media/export call,
// type/disposition decisions come from Drive mimeType only, byte caps hold
// even with custom Range headers, and media/export stream without
// whole-file buffering (the text path reads at most cap+1 bytes).
// disposition is "", "inline", or "download".
func (s *Service) Preview(ctx context.Context, userID, accountID, fileID, exportMime, disposition, rangeHdr string) (*PreviewStream, error) {
	if disposition != "" && disposition != "inline" && disposition != "download" {
		return nil, ErrBrowseValidation
	}
	if _, err := s.Get(ctx, userID, accountID); err != nil {
		return nil, err
	}
	tok, err := s.EnsureAccessToken(ctx, userID, accountID)
	if err != nil {
		return nil, err
	}
	meta, err := s.Google.GetFile(ctx, tok, fileID)
	if err != nil {
		return nil, s.mapBrowseErr(ctx, accountID, err)
	}
	if meta.Trashed {
		return nil, ErrNotFound
	}
	if meta.MimeType == folderMimeType || meta.MimeType == shortcutMimeType {
		return nil, ErrPreviewUnsupported
	}

	kind := previewDownload
	inline := false
	serveMime := meta.MimeType
	useExport := false
	var capBytes int64

	if isGoogleNative(meta.MimeType) {
		allowed, exportable := exportAllowlist[meta.MimeType]
		if !exportable {
			return nil, ErrPreviewUnsupported
		}
		exp := exportMime
		if exp == "" {
			exp = "application/pdf"
		}
		supported := false
		for _, m := range allowed {
			if m == exp {
				supported = true
				break
			}
		}
		if !supported {
			return nil, ErrExportUnsupported
		}
		useExport = true
		serveMime = exp
		switch {
		case isTextMime(exp):
			kind, capBytes, inline = previewText, s.previewCap(), true
		case exp == "application/pdf":
			kind, capBytes, inline = previewStream, s.pdfCap(), true
		default: // Office exports: controlled download
			kind, capBytes, inline = previewDownload, s.previewCap(), false
		}
	} else {
		if exportMime != "" {
			return nil, ErrExportUnsupported
		}
		switch {
		case isTextMime(meta.MimeType):
			kind, capBytes, inline = previewText, s.previewCap(), true
			if serveMime == "application/json" {
				serveMime = "text/plain; charset=utf-8"
			}
		case isInlineSafeStreamMime(meta.MimeType):
			kind, inline = previewStream, true
			if meta.MimeType == "application/pdf" || strings.HasPrefix(meta.MimeType, "video/") || strings.HasPrefix(meta.MimeType, "audio/") {
				capBytes = s.pdfCap()
			} else {
				capBytes = s.previewCap()
			}
		default:
			kind, capBytes, inline = previewDownload, s.previewCap(), false
		}
	}

	if disposition == "inline" && !inline {
		return nil, ErrPreviewUnsupported
	}
	if disposition == "download" {
		inline = false
		if kind == previewText {
			kind = previewDownload // explicit download: full bounded file, no truncation semantics
		}
	}

	// Known file size from metadata (binary files); -1 = unknown.
	size := int64(-1)
	if meta.Size != nil {
		if n, perr := strconv.ParseInt(*meta.Size, 10, 64); perr == nil {
			size = n
		}
	}

	rangeToSend := ""
	if kind != previewText && !useExport {
		if rangeHdr != "" {
			r, rerr := intersectRange(rangeHdr, size, capBytes)
			if rerr != nil {
				return nil, rerr
			}
			rangeToSend = r
		} else if size >= 0 && size > capBytes {
			return nil, ErrPreviewTooLarge // pre-stream: zero content bytes sent
		}
	}
	// Text previews and exports ignore Range (full bounded serve; exports
	// have no reliable upstream range support — see FR4 §3.6 table).

	var stream *googledrive.MediaStream
	if useExport {
		stream, err = s.Google.OpenExport(ctx, tok, fileID, serveMime)
	} else {
		stream, err = s.Google.OpenMedia(ctx, tok, fileID, rangeToSend)
	}
	if err != nil {
		return nil, err
	}
	fail := func(e error) (*PreviewStream, error) {
		stream.Body.Close()
		return nil, e
	}
	switch stream.StatusCode {
	case http.StatusOK, http.StatusPartialContent:
	case http.StatusRequestedRangeNotSatisfiable:
		return fail(ErrRangeNotSatisfiable)
	case http.StatusNotFound:
		return fail(ErrNotFound)
	case http.StatusForbidden:
		return fail(ErrUpstreamForbidden)
	case http.StatusUnauthorized:
		_ = s.markReauth(ctx, accountID)
		return fail(ErrReauthRequired)
	default:
		return fail(fmt.Errorf("google preview http %d", stream.StatusCode))
	}

	if kind == previewText {
		b, rerr := io.ReadAll(io.LimitReader(stream.Body, capBytes+1))
		stream.Body.Close()
		if rerr != nil {
			return nil, rerr
		}
		truncated := int64(len(b)) > capBytes
		if truncated {
			b = b[:capBytes]
		}
		return &PreviewStream{
			StatusCode: http.StatusOK, ContentType: serveMime,
			ContentLength: int64(len(b)), Inline: inline, Truncated: truncated,
			Filename: meta.Name, MimeType: serveMime,
			Body: io.NopCloser(bytes.NewReader(b)),
		}, nil
	}

	// Full-file serves whose upstream length already exceeds the cap are
	// rejected before a single byte reaches the client (exports included).
	if stream.StatusCode == http.StatusOK && stream.ContentLength > capBytes {
		return fail(ErrPreviewTooLarge)
	}
	contentType := stream.ContentType
	if contentType == "" {
		contentType = serveMime
	}
	return &PreviewStream{
		StatusCode: stream.StatusCode, ContentType: contentType,
		ContentLength: stream.ContentLength, ContentRange: stream.ContentRange,
		AcceptRanges: true, Inline: inline,
		Filename: meta.Name, MimeType: serveMime,
		Body: &limitedReadCloser{Reader: io.LimitReader(stream.Body, capBytes), Closer: stream.Body},
	}, nil
}
