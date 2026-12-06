/*
 * Copyright (c) 2026, WSO2 LLC. (https://www.wso2.com).
 *
 * WSO2 LLC. licenses this file to you under the Apache License,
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

package models

import (
	"encoding/json"
	"strings"
	"unicode/utf8"
)

// maxCPSyncErrorLen bounds the error text kept in cp_sync_info so an APIM response
// body can never grow the column without limit.
const maxCPSyncErrorLen = 1024

// cp_sync_info JSON keys. The document is a flat map of strings so that a controller
// from before this change, which reads it as map[string]string and only looks at
// "id" and "revision", keeps working on rows written by this version.
const (
	cpSyncKeyID               = "id"
	cpSyncKeyRevision         = "revision"
	cpSyncKeyPreviousID       = "previousId"
	cpSyncKeyPreviousRevision = "previousRevision"
	cpSyncKeyError            = "error"
	cpSyncKeyPermanent        = "permanent"
	cpSyncKeyPreviousError    = "previousError"
)

// CPSyncInfoData is the structured content of the cp_sync_info column for a
// bottom-up synced API.
type CPSyncInfoData struct {
	// ID and Revision identify the APIM API (and its deployed revision) the gateway API maps to.
	ID       string
	Revision string
	// PreviousID and PreviousRevision identify the APIM version that has to be undeployed
	// after a version change. They stay set until that undeploy has finished.
	PreviousID       string
	PreviousRevision string
	// Error is the last failure text; empty after a successful sync.
	Error string
	// Permanent marks Error as a failure that will not clear by retrying until the API is updated.
	Permanent bool
	// PreviousError records a permanent failure to undeploy the previous version. PreviousID and
	// PreviousRevision stay set with it, so the cleanup target is not lost. It does not block the
	// sync of the current version; the next update or a delete of the API tries the undeploy again.
	PreviousError string
}

// ParseCPSyncInfo reads a cp_sync_info value. It tolerates an empty value, the
// earlier {"id","revision"} JSON and the earlier plain error text (which carries
// no id and is kept as the error).
func ParseCPSyncInfo(raw string) CPSyncInfoData {
	var data CPSyncInfoData
	if strings.TrimSpace(raw) == "" {
		return data
	}
	var fields map[string]string
	if err := json.Unmarshal([]byte(raw), &fields); err != nil {
		data.Error = truncateCPSyncText(raw)
		return data
	}
	data.ID = fields[cpSyncKeyID]
	data.Revision = fields[cpSyncKeyRevision]
	data.PreviousID = fields[cpSyncKeyPreviousID]
	data.PreviousRevision = fields[cpSyncKeyPreviousRevision]
	data.Error = fields[cpSyncKeyError]
	data.Permanent = fields[cpSyncKeyPermanent] == "true"
	data.PreviousError = fields[cpSyncKeyPreviousError]
	return data
}

// Encode returns the cp_sync_info JSON. Empty fields are omitted, and an entirely
// empty value encodes to "{}".
func (d CPSyncInfoData) Encode() string {
	fields := map[string]string{}
	set := func(key, value string) {
		if value != "" {
			fields[key] = value
		}
	}
	set(cpSyncKeyID, d.ID)
	set(cpSyncKeyRevision, d.Revision)
	set(cpSyncKeyPreviousID, d.PreviousID)
	set(cpSyncKeyPreviousRevision, d.PreviousRevision)
	set(cpSyncKeyError, truncateCPSyncText(d.Error))
	if d.Permanent {
		fields[cpSyncKeyPermanent] = "true"
	}
	set(cpSyncKeyPreviousError, truncateCPSyncText(d.PreviousError))
	// A map of strings always marshals, so the error cannot happen.
	out, _ := json.Marshal(fields)
	return string(out)
}

func truncateCPSyncText(s string) string {
	if len(s) <= maxCPSyncErrorLen {
		return s
	}
	cut := maxCPSyncErrorLen
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}
