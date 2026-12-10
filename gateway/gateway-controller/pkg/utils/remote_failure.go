/*
 * Copyright (c) 2026, Choreo Labs LLC. (https://choreolabs.com).
 *
 * Choreo Labs LLC licenses this file to you under the Apache License,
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

package utils

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
)

// Errors about what a remote server sent must not repeat it: the HTTP client's errors quote a
// redirect's Location and the address it leads to (even a failed connection names it) and the
// response line it could not read, and encoding/json names a character or a number of the
// payload. The two functions below turn such errors into ones that say what went wrong
// without the server's text, for the controller's logs.

// errNoUsableAnswer stands for every failure whose own text may hold what the server chose.
var errNoUsableAnswer = errors.New("no usable answer: a redirect that cannot be followed, or a response that is not valid HTTP")

// SendFailure is err, what the HTTP client returned for req, without text the server chose.
// What the network layer reports on its own is kept (a refused or reset connection, a
// timeout, a cancellation, a failed lookup) when the request was not redirected; a
// certificate failure is described by its kind, as its text names what the certificate says;
// anything else becomes errNoUsableAnswer.
func SendFailure(req *http.Request, err error) error {
	if err == nil {
		return nil
	}
	cause := err
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		if urlErr.URL != req.URL.String() {
			return errNoUsableAnswer // after a redirect, the address is the server's
		}
		cause = urlErr.Err
	}
	var certErr *tls.CertificateVerificationError
	if errors.As(cause, &certErr) {
		return certificateFailure(certErr.Err)
	}
	var netErr net.Error
	switch {
	case errors.Is(cause, context.DeadlineExceeded), errors.Is(cause, context.Canceled),
		errors.Is(cause, io.EOF), errors.Is(cause, io.ErrUnexpectedEOF),
		errors.As(cause, &netErr):
		return cause
	}
	return errNoUsableAnswer
}

// certificateFailure says why the server's certificate was not accepted. The client's own text
// carries the certificate's DNS names, its authority's name and its dates, which the server
// chose, so the kind of failure is all that is kept.
func certificateFailure(err error) error {
	var hostErr x509.HostnameError
	var authorityErr x509.UnknownAuthorityError
	var invalidErr x509.CertificateInvalidError
	switch {
	case errors.As(err, &hostErr):
		return errors.New("tls: the certificate is not valid for the control plane's address")
	case errors.As(err, &authorityErr):
		return errors.New("tls: the certificate is not signed by a trusted authority")
	case errors.As(err, &invalidErr) && invalidErr.Reason == x509.Expired:
		return errors.New("tls: the certificate has expired or is not yet valid")
	}
	return errors.New("tls: the certificate could not be verified")
}

// DecodeFailure says why a JSON payload could not be decoded: the field and the type it
// needs, or the byte where the text stopped being JSON, never a character or a number the
// payload held.
func DecodeFailure(err error) error {
	if err == nil {
		return nil
	}
	var typeErr *json.UnmarshalTypeError
	var syntaxErr *json.SyntaxError
	switch {
	case errors.As(err, &typeErr):
		if typeErr.Field == "" {
			return fmt.Errorf("the payload is not a %s", typeErr.Type)
		}
		return fmt.Errorf("%s is not a %s", typeErr.Field, typeErr.Type)
	case errors.As(err, &syntaxErr):
		return fmt.Errorf("not valid JSON at byte %d", syntaxErr.Offset)
	}
	return errors.New("could not be decoded")
}
