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

import type { JSX } from 'react';
import { Alert, Box } from '@wso2/oxygen-ui';
import type { SxProps, Theme } from '@mui/material/styles';
import { FormattedMessage } from 'react-intl';

export type SecretReferenceNoteProps = {
  sx?: SxProps<Theme>;
};

/**
 * A short note for places where users enter policy parameters, telling them to
 * keep secrets out of the form: add the secret to the gateway (its REST API)
 * and reference it with {{ secret "key" }}. The gateway resolves the reference
 * from its own store; the control plane only stores the reference.
 *
 * Shared so guardrail drawers for providers, proxies and MCP show one wording.
 */
export default function SecretReferenceNote({
  sx,
}: SecretReferenceNoteProps): JSX.Element {
  return (
    <Alert severity="info" data-testid="secret-reference-note" sx={sx}>
      <FormattedMessage
        id="aiWorkspace.components.common.SecretReferenceNote.message"
        defaultMessage="Don't paste secrets here. Add them to your gateway, then use {placeholder} instead."
        values={{
          placeholder: (
            <Box
              component="code"
              sx={{
                fontFamily: 'monospace',
                fontSize: '0.85em',
                px: 0.5,
                borderRadius: 0.5,
                bgcolor: 'action.hover',
                whiteSpace: 'nowrap',
              }}
            >
              {'{{ secret "key" }}'}
            </Box>
          ),
        }}
      />
    </Alert>
  );
}
