/*
 * Copyright (c) 2026, WSO2 LLC. (https://www.wso2.com).
 *
 * WSO2 LLC. licenses this file to you under the Apache License,
 * Version 2.0 (the "License"); you may not use this file except in compliance
 * with the License. You may obtain a copy of the License at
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
	"mime/multipart"
	"net/url"
	"strings"

	"github.com/wso2/api-platform/tests/framework/core/util/httpx"
	"github.com/wso2/api-platform/tests/framework/core/util/tcontext"
)

// Content fixture bytes, the on-premises suite's (suites/it apiportal). contentIconPNG is the
// default icon; contentAlternateIconPNG differs from it so a replacement can be told apart.
const (
	contentIconPNG          = "89504e470d0a1a0a0000000d49484452000000010000000108060000001f15c4890000000d49444154789c6360000002000100ffff03000006000557bfabd40000000049454e44ae426082"
	contentAlternateIconPNG = "89504e470d0a1a0a0000000d49484452000000010000000108060000001f15c4890000000a49444154789c6300010000050001aabbccdd0000000049454e44ae426082"
	contentLandingPage      = "<section>API Portal content</section>"
	contentHowToDoc         = "# Setup guide\n\nCall the ping operation with your subscription token.\n"
	contentOverviewDoc      = "# Overview\n\nThis API answers ping requests.\n"
	contentExtraDoc         = "# Extra guide\n\nAdded by a later upload.\n"
)

// registerPortalContentSteps binds the steps that upload an API's content to the portal and compare
// the bytes the portal serves.
func (s *Steps) registerPortalContentSteps(sc stepRegistrar) {
	sc.Step(`^the (portal administrator|consumer) (POST|PUT)s API content "([^"]*)" for the synthetic REST API on the managed API Portal$`,
		s.uploadAPIContent)
	sc.Step(`^the cloud API response body should equal hex "([0-9a-fA-F]+)"$`, s.assertBodyHex)
	sc.Step(`^I store the cloud API response body as "([^"]*)"$`, s.storeResponseBody)
	sc.Step(`^the cloud API response body should equal the stored "([^"]*)"$`, s.assertBodyStored)
}

type contentEntry struct {
	name    string
	content []byte
	stored  bool
}

// contentZip builds the content archive for a variant, as the on-premises suite does. Every archive
// has one wrapper folder (bundle/), the layout the portal accepts:
//
//	default           web/api-content.hbs (landing page) and web/api-icon.png
//	alternate         the same with a different icon
//	with-docs         default plus docs/HowTo/setup.md and a top-level docs/overview.md
//	skips             default plus a nested web/nested/deep.md and an unsupported web/run.sh
//	no-content-dirs   only bundle/readme.txt, with neither web/ nor docs/
//	replace-and-add   the alternate icon and docs/HowTo/extra.md, without the landing page
//	near-limit        default plus a stored web/large.png just under the upload limit
//	oversized         default plus a stored web/large.png just over the upload limit
func contentZip(variant string) ([]byte, error) {
	icon, err := hex.DecodeString(contentIconPNG)
	if err != nil {
		return nil, err
	}
	alternate, err := hex.DecodeString(contentAlternateIconPNG)
	if err != nil {
		return nil, err
	}
	base := []contentEntry{
		{name: "bundle/web/api-content.hbs", content: []byte(contentLandingPage)},
		{name: "bundle/web/api-icon.png", content: icon},
	}
	var entries []contentEntry
	switch variant {
	case "default":
		entries = base
	case "alternate":
		entries = []contentEntry{base[0], {name: "bundle/web/api-icon.png", content: alternate}}
	case "with-docs":
		entries = append(base,
			contentEntry{name: "bundle/docs/HowTo/setup.md", content: []byte(contentHowToDoc)},
			contentEntry{name: "bundle/docs/overview.md", content: []byte(contentOverviewDoc)})
	case "skips":
		entries = append(base,
			contentEntry{name: "bundle/web/nested/deep.md", content: []byte("# Nested\n")},
			contentEntry{name: "bundle/web/run.sh", content: []byte("echo unsupported\n")})
	case "no-content-dirs":
		entries = []contentEntry{{name: "bundle/readme.txt", content: []byte("no web or docs folder")}}
	case "replace-and-add":
		entries = []contentEntry{
			{name: "bundle/web/api-icon.png", content: alternate},
			{name: "bundle/docs/HowTo/extra.md", content: []byte(contentExtraDoc)},
		}
	case "near-limit":
		entries = append(base, contentEntry{name: "bundle/web/large.png", content: make([]byte, uploadNearLimitBytes), stored: true})
	case "oversized":
		entries = append(base, contentEntry{name: "bundle/web/large.png", content: make([]byte, uploadOversizedBytes), stored: true})
	default:
		return nil, fmt.Errorf("unknown API content variant %q", variant)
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

// uploadAPIContent sends a content archive to the synthetic REST API's assets on the portal, as the
// portal administrator or the consumer, and publishes the answer.
func (s *Steps) uploadAPIContent(ctx context.Context, actor, method, variant string) error {
	api, err := requiredValue(ctx, keyAPIID)
	if err != nil {
		return err
	}
	return s.uploadContent(ctx, actor, method, variant, api)
}

// uploadContent sends a content archive to an API's assets on the portal and publishes the answer.
func (s *Steps) uploadContent(ctx context.Context, actor, method, variant, api string) error {
	browser, err := portalActorBrowser(ctx, actor)
	if err != nil {
		return err
	}
	archive, err := contentZip(strings.ToLower(strings.TrimSpace(variant)))
	if err != nil {
		return err
	}
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("content", "content.zip")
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
	resp, err := browser.apiRawRequest(ctx, method, "/apis/"+url.PathEscape(api)+"/assets", body.Bytes(), writer.FormDataContentType())
	if err != nil {
		return err
	}
	return s.publishPortalAnswer(ctx, resp)
}

// assertBodyHex checks that the published response body is exactly the bytes the hex spells.
func (s *Steps) assertBodyHex(ctx context.Context, expected string) error {
	want, err := hex.DecodeString(strings.TrimSpace(expected))
	if err != nil {
		return fmt.Errorf("decoding the expected bytes: %w", err)
	}
	response, err := httpx.Published(ctx)
	if err != nil {
		return err
	}
	if !bytes.Equal(response.Body, want) {
		return fmt.Errorf("the response body is %d bytes that differ from the %d expected (%s)", len(response.Body), len(want), response.Describe())
	}
	return nil
}

// storeResponseBody keeps the published response body, hex-encoded, for a later comparison.
func (s *Steps) storeResponseBody(ctx context.Context, key string) error {
	response, err := httpx.Published(ctx)
	if err != nil {
		return err
	}
	return tcontext.Set(ctx, strings.TrimSpace(key), hex.EncodeToString(response.Body))
}

// assertBodyStored checks that the published response body is the one an earlier step kept.
func (s *Steps) assertBodyStored(ctx context.Context, key string) error {
	stored, err := requiredValue(ctx, strings.TrimSpace(key))
	if err != nil {
		return err
	}
	return s.assertBodyHex(ctx, stored)
}
