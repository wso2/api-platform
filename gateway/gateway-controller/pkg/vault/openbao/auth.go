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

package openbao

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
)

var errObsoleteRead = errors.New("obsolete credential read")

// tokenFileAuth caches the token until OpenBao denies a read. The pointer
// distinguishes the token used for that read from a concurrent refresh.
type tokenFileAuth struct {
	readToken func() (string, error)
	cached    atomic.Pointer[string]
	mu        sync.Mutex
	pending   *tokenRead
}

func (a *tokenFileAuth) token(ctx context.Context) (*string, error) {
	for {
		cached := a.cached.Load()
		if cached != nil && *cached != "" {
			return cached, nil
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		tok, err := a.readWithContext(ctx, cached)
		if err == errObsoleteRead {
			continue
		}
		if err != nil {
			return nil, err
		}
		if a.cached.CompareAndSwap(cached, &tok) {
			return &tok, nil
		}
	}
}

func (a *tokenFileAuth) invalidate(tok *string) {
	// A new empty pointer gives this invalidation its own generation. A
	// concurrent file read can only publish into the generation it started in.
	empty := ""
	a.cached.CompareAndSwap(tok, &empty)
}

type tokenRead struct {
	generation *string
	done       chan struct{}
	token      string
	err        error
}

// Even a regular file can live on a stalled mount. Share the pending read
// so repeated timeouts cannot accumulate blocked workers. Only a live caller
// can publish the result to the current cache generation.
func (a *tokenFileAuth) readWithContext(ctx context.Context, generation *string) (string, error) {
	if ctx.Done() == nil {
		return a.readToken()
	}
	a.mu.Lock()
	read := a.pending
	if read == nil {
		read = &tokenRead{generation: generation, done: make(chan struct{})}
		a.pending = read
		go func() {
			read.token, read.err = a.readToken()
			a.mu.Lock()
			a.pending = nil
			close(read.done)
			a.mu.Unlock()
		}()
	}
	a.mu.Unlock()
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case <-read.done:
		if read.generation != generation {
			// A caller that raced invalidation may wait for an older read,
			// but must never install that read in the new generation.
			return "", errObsoleteRead
		}
		return read.token, read.err
	}
}
