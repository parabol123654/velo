package server

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/parabol123654/velo/internal/db"
)

func sanitizeFilename(name string) string {
	base := filepath.Base(strings.TrimSpace(name))
	if base == "" || base == "." || base == "/" {
		return "upload.bin"
	}
	var sb strings.Builder
	for _, r := range base {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '-' || r == '_' {
			sb.WriteRune(r)
		} else {
			sb.WriteByte('_')
		}
	}
	out := sb.String()
	// Only dots ("..") would make a URL the router cleans away.
	if strings.Trim(out, ".") == "" {
		return "upload.bin"
	}
	// The storage name adds 25 bytes; keep it well under the usual 255-byte
	// file name limit. out is ASCII, so cutting bytes is safe.
	const maxName = 100
	if len(out) > maxName {
		ext := filepath.Ext(out)
		if len(ext) > 16 {
			ext = ""
		}
		out = out[:maxName-len(ext)] + ext
	}
	return out
}

func (s *Server) handleUploadAttachment(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxUploadSize)
	if err := r.ParseMultipartForm(maxUploadSize); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "file exceeds 20MB limit or invalid multipart"})
		return
	}
	// A token may only attach to issues in its projects; check before writing the file.
	// issue_id may be an id or an identifier (KEY-N); the row stores the id.
	issueID := ""
	if ref := strings.TrimSpace(r.FormValue("issue_id")); ref != "" {
		iss, err := s.store.GetIssue(ref)
		if err != nil {
			writeErr(w, err)
			return
		}
		if err := checkProject(r, iss.ProjectID); err != nil {
			writeErr(w, err)
			return
		}
		issueID = iss.ID
	}
	file, hdr, err := r.FormFile("file")
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "missing file field"})
		return
	}
	defer file.Close()

	cleanName := sanitizeFilename(hdr.Filename)
	var randBuf [12]byte
	_, _ = rand.Read(randBuf[:])
	storageName := hex.EncodeToString(randBuf[:]) + "_" + cleanName
	dstPath := filepath.Join(s.uploadsDir, storageName)

	dst, err := os.Create(dstPath)
	if err != nil {
		writeErr(w, err)
		return
	}
	written, copyErr := io.Copy(dst, file)
	_ = dst.Close()
	if copyErr != nil {
		_ = os.Remove(dstPath)
		writeErr(w, copyErr)
		return
	}

	ct := hdr.Header.Get("Content-Type")
	if ct == "" || ct == "application/octet-stream" {
		if byExt := mime.TypeByExtension(strings.ToLower(filepath.Ext(cleanName))); byExt != "" {
			ct = byExt
		}
	}
	if ct == "" {
		ct = "application/octet-stream"
	}

	att, err := s.store.CreateAttachment(currentUser(r).ID, issueID, cleanName, ct, storageName, written)
	if err != nil {
		_ = os.Remove(dstPath)
		writeErr(w, err)
		return
	}

	md := fmt.Sprintf("[%s](%s)", att.Filename, att.URL)
	if inlineImage(ct) { // others (an SVG, say) download, so they would show as broken images
		md = "!" + md
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"attachment": att,
		"markdown":   md,
	})
}

// inlineImage reports whether an upload of this type is shown inline; any
// other is served as a download.
func inlineImage(contentType string) bool {
	switch contentType {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		return true
	}
	return false
}

func (s *Server) handleServeAttachment(w http.ResponseWriter, r *http.Request) {
	att, err := s.store.GetAttachment(r.PathValue("id"))
	if err != nil {
		writeErr(w, err)
		return
	}
	// An upload no issue owns yet (or anymore) belongs to no project: only its
	// uploader and admins see it, and never through a project-restricted token.
	if att.IssueID == "" {
		u, t := currentUser(r), currentToken(r)
		if (t != nil && t.Restricted()) || (u.ID != att.UploaderID && u.Role != "admin") {
			writeErr(w, db.ErrNotFound)
			return
		}
	}
	w.Header().Set("Content-Security-Policy", "default-src 'none'; img-src 'self'; style-src 'unsafe-inline'; sandbox")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	// Open before the download headers, so an error is a plain JSON reply.
	// ServeContent, not ServeFile: ServeFile redirects a path ending in
	// /index.html, which made an upload with that name unreachable.
	f, err := os.Open(filepath.Join(s.uploadsDir, att.StorageName))
	if errors.Is(err, fs.ErrNotExist) {
		writeErr(w, db.ErrNotFound)
		return
	}
	if err != nil {
		writeErr(w, err)
		return
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		writeErr(w, err)
		return
	}
	if inlineImage(att.ContentType) {
		// The type that made it safe inline, not one ServeFile would guess
		// from the file name (an .svg uploaded as image/png).
		w.Header().Set("Content-Type", att.ContentType)
	} else {
		// A download, never a page: not the type ServeFile would guess
		// from the file name (text/html for an .html upload).
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", att.Filename))
	}
	http.ServeContent(w, r, att.Filename, fi.ModTime(), f)
}

// removeUploads deletes the files of attachments the store has deleted. A file
// that cannot be removed is only logged: it has no row, so nothing serves it.
func (s *Server) removeUploads(storageNames []string) {
	for _, name := range storageNames {
		if err := os.Remove(filepath.Join(s.uploadsDir, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			log.Printf("remove upload %s: %v", name, err)
		}
	}
}
