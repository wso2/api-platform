/*
 * Copyright (c) 2026, Choreo Labs LLC. (https://choreolabs.com).
 *
 * Choreo Labs licenses this file to you under the Apache License,
 * Version 2.0 (the "License"); you may not use this file except
 * in compliance with the License.
 * You may obtain a copy of the License at
 *
 * http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing,
 * software distributed under the License is distributed on an
 * "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY
 * KIND, either express or implied.  See the License for the
 * specific language governing permissions and limitations
 * under the License.
 */

package cloudconsole

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/hex"
	"fmt"
	"io"
	"maps"
	"mime/multipart"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"

	"github.com/wso2/api-platform/tests/framework/core/util/httpx"
)

const (
	// themeOversizedBytes is past the portal's default upload limit (10 MiB).
	themeOversizedBytes = 11 << 20
	// maxThemeArchiveEntries, maxThemeEntryBytes and maxThemeArchiveBytes bound what an exported theme is read into.
	maxThemeArchiveEntries = 512
	maxThemeEntryBytes     = 16 << 20
	maxThemeArchiveBytes   = 64 << 20

	themeImagePNG = "89504e470d0a1a0a0000000d49484452000000010000000108060000001f15c4890000000d49444154789c63d0ab35fa0f00039701ddcce659270000000049454e44ae426082"
	themeIconICO  = "0000010001000101000001002000460000001600000089504e470d0a1a0a0000000d49484452000000010000000108060000001f15c4890000000d49444154789c63d0ab35fa0f00039701ddcce659270000000049454e44ae426082"
	themeCSS      = "body { color: #123456; }"
	themeScript   = "window.themeScript = true;"
)

// registerPortalThemeSteps binds the steps that apply a theme to a view of the portal and check the
// theme the portal exports.
func (s *Steps) registerPortalThemeSteps(sc stepRegistrar) {
	sc.Step(`^the (portal administrator|consumer) applies theme "([^"]*)" to view "([^"]*)" on the managed API Portal$`, s.applyTheme)
	sc.Step(`^the cloud API response should be an archive holding the files of theme "([^"]*)"$`, s.assertExportedTheme)
	sc.Step(`^the cloud API response should be an archive that (holds|does not hold) "([^"]*)"$`, s.assertArchiveEntry)
}

type themeEntry struct {
	name    string
	content []byte
	stored  bool
}

// themeZip builds the theme archive for a variant, as the on-premises suite does. Every archive has
// the single wrapper folder (theme/) a theme needs:
//
//	default, favicon, new, old   styles/main.css and one image (brand-mark.png, favicon.ico, new.png, old.png)
//	unsupported                  only an .exe file, so the archive holds no theme file
//	scripts-only                 only scripts/app.js, so the archive holds no theme file
//	with-script                  the default theme plus scripts/app.js
//	script-in-template           the default theme plus a partial that embeds a <script> element
//	zip-slip                     the default theme plus an entry outside the extraction root
//	oversized                    the default theme plus an image past the upload limit
//	near-limit                   the default theme plus an image just under the upload limit
func themeZip(variant string) ([]byte, error) {
	image, err := hex.DecodeString(themeImagePNG)
	if err != nil {
		return nil, err
	}
	favicon, err := hex.DecodeString(themeIconICO)
	if err != nil {
		return nil, err
	}
	themed := func(imageName string, imageBytes []byte, extra ...themeEntry) []themeEntry {
		return append([]themeEntry{
			{name: "theme/styles/main.css", content: []byte(themeCSS)},
			{name: "theme/images/" + imageName, content: imageBytes},
		}, extra...)
	}
	var entries []themeEntry
	switch variant {
	case "default":
		entries = themed("brand-mark.png", image)
	case "favicon":
		entries = themed("favicon.ico", favicon)
	case "new":
		entries = themed("new.png", image)
	case "old":
		entries = themed("old.png", image)
	case "unsupported":
		entries = []themeEntry{{name: "theme/evil.exe", content: []byte("MZ")}}
	case "scripts-only":
		entries = []themeEntry{{name: "theme/scripts/app.js", content: []byte(themeScript)}}
	case "with-script":
		entries = themed("brand-mark.png", image, themeEntry{name: "theme/scripts/app.js", content: []byte(themeScript)})
	case "script-in-template":
		entries = themed("brand-mark.png", image,
			themeEntry{name: "theme/partials/header.hbs", content: []byte("<header><script>" + themeScript + "</script></header>")})
	case "zip-slip":
		entries = themed("brand-mark.png", image, themeEntry{name: "../outside.css", content: []byte(themeCSS)})
	case "oversized":
		entries = themed("brand-mark.png", image, themeEntry{name: "theme/images/large.png", content: make([]byte, themeOversizedBytes), stored: true})
	case "near-limit":
		entries = themed("brand-mark.png", image, themeEntry{name: "theme/images/large.png", content: make([]byte, uploadNearLimitBytes), stored: true})
	default:
		return nil, fmt.Errorf("unknown theme variant %q", variant)
	}
	var out bytes.Buffer
	archive := zip.NewWriter(&out)
	for _, entry := range entries {
		header := &zip.FileHeader{Name: entry.name, Method: zip.Deflate}
		if entry.stored {
			header.Method = zip.Store
		}
		file, err := archive.CreateHeader(header)
		if err != nil {
			return nil, err
		}
		if _, err := file.Write(entry.content); err != nil {
			return nil, err
		}
	}
	if err := archive.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// applyTheme uploads a theme archive to a view, as the portal administrator or the consumer, and
// publishes the answer.
func (s *Steps) applyTheme(ctx context.Context, actor, variant, view string) error {
	view, err := expandCloudValue(ctx, view)
	if err != nil {
		return err
	}
	if view == "" {
		return fmt.Errorf("a theme is applied to a view")
	}
	browser, err := portalActorBrowser(ctx, actor)
	if err != nil {
		return err
	}
	archive, err := themeZip(strings.ToLower(strings.TrimSpace(variant)))
	if err != nil {
		return err
	}
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("file", "theme.zip")
	if err != nil {
		return err
	}
	if _, err := part.Write(archive); err != nil {
		return err
	}
	if err := writer.Close(); err != nil {
		return err
	}
	httpx.ClearPublished(ctx)
	resp, err := browser.apiRawRequest(ctx, http.MethodPost, "/views/"+url.PathEscape(view)+"/apply-theme", body.Bytes(),
		writer.FormDataContentType())
	if err != nil {
		return err
	}
	return s.publishPortalAnswer(ctx, resp)
}

// assertExportedTheme checks that the published answer is an archive holding every file of the
// theme variant with the same bytes. The wrapper folder an upload needs is not part of a theme
// file's identity, so files are matched below it.
func (s *Steps) assertExportedTheme(ctx context.Context, variant string) error {
	response, err := httpx.Published(ctx)
	if err != nil {
		return err
	}
	uploaded, err := themeZip(strings.ToLower(strings.TrimSpace(variant)))
	if err != nil {
		return err
	}
	return checkExportedTheme(response.Body, uploaded)
}

// assertArchiveEntry reads the published response as a ZIP archive and checks whether it holds a
// file at the path, inside the archive's wrapper folder or at its root.
func (s *Steps) assertArchiveEntry(ctx context.Context, verdict, name string) error {
	response, err := httpx.Published(ctx)
	if err != nil {
		return err
	}
	files, err := readThemeArchive(response.Body)
	if err != nil {
		return fmt.Errorf("the response is not a usable archive: %w", err)
	}
	return checkArchiveEntry(files, verdict == "holds", strings.Trim(strings.TrimSpace(name), "/"))
}

func checkArchiveEntry(files map[string][]byte, want bool, name string) error {
	held := false
	for entry := range files {
		if wrapper, found := strings.CutSuffix(entry, "/"+name); entry == name || found && !strings.Contains(wrapper, "/") {
			held = true
			break
		}
	}
	if held != want {
		names := slices.Sorted(maps.Keys(files))
		return fmt.Errorf("the archive's %d files %v: want %q held %t", len(names), names, name, want)
	}
	return nil
}

func checkExportedTheme(exported, uploaded []byte) error {
	exportedFiles, err := readThemeArchive(exported)
	if err != nil {
		return fmt.Errorf("the exported theme is not a usable archive: %w", err)
	}
	uploadedFiles, err := readThemeArchive(uploaded)
	if err != nil {
		return fmt.Errorf("reading the uploaded theme: %w", err)
	}
	for name, content := range uploadedFiles {
		_, relative, ok := strings.Cut(name, "/")
		if !ok {
			relative = name
		}
		found := false
		for exportedName, exportedContent := range exportedFiles {
			// The export may hold the theme at its root or below one wrapper directory, never deeper.
			if wrapper, found := strings.CutSuffix(exportedName, "/"+relative); exportedName != relative && (!found || strings.Contains(wrapper, "/")) {
				continue
			}
			if !bytes.Equal(exportedContent, content) {
				return fmt.Errorf("exported theme file %q differs from the uploaded file", exportedName)
			}
			found = true
		}
		if !found {
			return fmt.Errorf("exported theme has no file %q", relative)
		}
	}
	return nil
}

// readThemeArchive reads a ZIP archive's files, refusing an entry outside the archive root or a
// path held twice, and bounding how many entries, how many bytes of each and how many in all it
// reads.
func readThemeArchive(archive []byte) (map[string][]byte, error) {
	reader, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	if err != nil {
		return nil, err
	}
	if len(reader.File) > maxThemeArchiveEntries {
		return nil, fmt.Errorf("archive holds %d entries, more than the %d allowed", len(reader.File), maxThemeArchiveEntries)
	}
	files := make(map[string][]byte, len(reader.File))
	remaining := int64(maxThemeArchiveBytes)
	for _, entry := range reader.File {
		if path.IsAbs(entry.Name) || slices.Contains(strings.Split(entry.Name, "/"), "..") {
			return nil, fmt.Errorf("archive entry %q is outside the archive root", entry.Name)
		}
		if strings.HasSuffix(entry.Name, "/") {
			continue
		}
		if _, held := files[entry.Name]; held {
			return nil, fmt.Errorf("archive holds %q twice", entry.Name)
		}
		file, err := entry.Open()
		if err != nil {
			return nil, fmt.Errorf("archive entry %q: %w", entry.Name, err)
		}
		content, err := io.ReadAll(io.LimitReader(file, min(maxThemeEntryBytes, remaining)+1))
		_ = file.Close()
		if err != nil {
			return nil, fmt.Errorf("archive entry %q: %w", entry.Name, err)
		}
		if len(content) > maxThemeEntryBytes {
			return nil, fmt.Errorf("archive entry %q is larger than %d bytes", entry.Name, maxThemeEntryBytes)
		}
		if remaining -= int64(len(content)); remaining < 0 {
			return nil, fmt.Errorf("archive's files are larger than %d bytes in all", maxThemeArchiveBytes)
		}
		files[entry.Name] = content
	}
	return files, nil
}
