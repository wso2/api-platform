/*
 *  Copyright (c) 2026, WSO2 LLC. (http://www.wso2.com) All Rights Reserved.
 *
 *  Licensed under the Apache License, Version 2.0 (the "License");
 *  you may not use this file except in compliance with the License.
 *  You may obtain a copy of the License at
 *
 *  http://www.apache.org/licenses/LICENSE-2.0
 *
 *  Unless required by applicable law or agreed to in writing, software
 *  distributed under the License is distributed on an "AS IS" BASIS,
 *  WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 *  See the License for the specific language governing permissions and
 *  limitations under the License.
 *
 */
package callerctx

import (
	"log/slog"
	"sync/atomic"
)

// Observer receives the signals the engine turns into metrics (D16). Labels are key-manager and
// policy names from operator configuration.
type Observer struct {
	// ConfigInvalid is called when a policy compiles a key manager's caller block, with
	// invalid=true when the key manager is refused (D14, D18).
	ConfigInvalid func(policyName, keyManager string, invalid bool)
}

var observer atomic.Pointer[Observer]

// SetObserver installs the engine's observer. The first call wins; later calls are ignored
// and logged.
func SetObserver(o Observer) {
	if !observer.CompareAndSwap(nil, &o) {
		slog.Warn("callerctx: SetObserver called more than once; ignored")
	}
}

// ReportConfig is called by an auth policy after it decides whether a key manager's caller
// block is usable, so the engine can expose policy_engine_caller_config_invalid.
func ReportConfig(policyName, keyManager string, invalid bool) {
	if p := observer.Load(); p != nil && p.ConfigInvalid != nil {
		p.ConfigInvalid(policyName, keyManager, invalid)
	}
}
