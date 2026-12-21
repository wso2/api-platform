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

import { describe, expect, it } from 'vitest';

import type { EditableField, GatewayConfiguration } from '../types';
import {
  fieldForLabelledMessage,
  fieldForServerMessage,
  validateFieldValue,
  validateForm,
  withoutPathPrefix,
} from './validate';

/*
 * Every expected message below is the sentence the PLATFORM returns for the
 * same value -- taken from the rejection list run against a cluster on
 * 2026-08-30 (and the config_toml ones on 2026-08-31) -- MINUS its leading
 * setting path. A user must read the same wording whichever side caught it, so
 * a drift in the words is still a real defect; only the path is dropped, and it
 * is dropped on both sides (see `withoutPathPrefix` for the server's copy)
 * because these render under a control whose label already names the setting.
 */

const LOG_LEVEL: EditableField = {
  label: 'Gateway controller log level',
  path: 'gateway.config.controller.logging.level',
  type: 'enum',
  values: ['debug', 'info', 'warn', 'error'],
};

const ACCESS_LOGS: EditableField = {
  path: 'gateway.config.router.access_logs.enabled',
  type: 'boolean',
};

const ROUTE_TIMEOUT: EditableField = {
  max: '300000',
  min: '1000',
  path: 'gateway.config.router.upstream.timeouts.route_timeout_ms',
  type: 'integer',
};

const COST_SCALE: EditableField = {
  max: '1000000000000',
  min: '1',
  path: 'gateway.config.policy_configurations.llm_cost_ratelimit_v1.cost_scale_factor',
  type: 'integer',
};

const CLEANUP: EditableField = {
  max: '1h',
  min: '30s',
  path: 'gateway.config.policy_configurations.ratelimit_v1.memory.cleanup_interval',
  type: 'duration',
};

const CPU_REQUEST: EditableField = {
  max: '4',
  min: '50m',
  path: 'gateway.controller.deployment.resources.requests.cpu',
  type: 'quantity',
};

const MEMORY_REQUEST: EditableField = {
  max: '8Gi',
  min: '128Mi',
  path: 'gateway.controller.deployment.resources.requests.memory',
  type: 'quantity',
};

const MEMORY_LIMIT: EditableField = {
  label: 'Gateway controller memory limit',
  max: '8Gi',
  min: '128Mi',
  path: 'gateway.controller.deployment.resources.limits.memory',
  type: 'quantity',
};

const ERROR_MESSAGE: EditableField = {
  format: 'text',
  max: '256',
  min: '1',
  path: 'gateway.config.policy_configurations.jwtauth_v1.errormessage',
  type: 'string',
};

const UPSTREAM_TLS: EditableField = {
  labels: { TLS1_2: 'TLS 1.2', TLS1_3: 'TLS 1.3' },
  path: 'gateway.config.router.upstream.tls.minimum_protocol_version',
  type: 'enum',
  values: ['TLS1_2', 'TLS1_3'],
};

const SERVER_HEADER: EditableField = {
  format: 'header-value',
  max: '64',
  path: 'gateway.config.router.http_listener.server_header_value',
  type: 'string',
};

describe('validateFieldValue', () => {
  it('passes an untouched field', () => {
    expect(validateFieldValue(ROUTE_TIMEOUT, undefined)).toBeNull();
  });

  it('names the permitted values for an enum', () => {
    expect(validateFieldValue(LOG_LEVEL, 'debug')).toBeNull();
    expect(validateFieldValue(LOG_LEVEL, 'trace')).toBe(
      'Must be one of debug, info, warn, error'
    );
  });

  it('names enum options by their labels, and takes only the value', () => {
    expect(validateFieldValue(UPSTREAM_TLS, 'TLS1_3')).toBeNull();
    expect(validateFieldValue(UPSTREAM_TLS, 'TLS 1.3')).toBe(
      'Must be one of TLS 1.2, TLS 1.3'
    );
  });

  it('holds a header value to printable ASCII with no surrounding space', () => {
    expect(validateFieldValue(SERVER_HEADER, 'WSO2 API Platform')).toBeNull();
    expect(validateFieldValue(SERVER_HEADER, '')).toBeNull();
    expect(validateFieldValue(SERVER_HEADER, 'Acmé')).toBe(
      'Must be printable ASCII'
    );
    expect(validateFieldValue(SERVER_HEADER, 'acme\tgateway')).toBe(
      'Must be printable ASCII'
    );
    expect(validateFieldValue(SERVER_HEADER, ' acme')).toBe(
      'Must not start or end with a space'
    );
    expect(validateFieldValue(SERVER_HEADER, 'acme ')).toBe(
      'Must not start or end with a space'
    );
  });

  it('refuses a string for a boolean', () => {
    expect(validateFieldValue(ACCESS_LOGS, false)).toBeNull();
    // A literal "yes" is a 400 on the wire, so the widget must never send one.
    expect(validateFieldValue(ACCESS_LOGS, 'yes')).toBe(
      'Must be true or false'
    );
  });

  it('bounds an integer, and reports the bound the platform declared', () => {
    expect(validateFieldValue(ROUTE_TIMEOUT, 60000)).toBeNull();
    expect(validateFieldValue(ROUTE_TIMEOUT, 999)).toBe(
      'Must be between 1000 and 300000'
    );
    expect(validateFieldValue(ROUTE_TIMEOUT, 300001)).not.toBeNull();
  });

  it('refuses a non-integer, an emptied input and a value past 2^53', () => {
    expect(validateFieldValue(ROUTE_TIMEOUT, 1500.5)).toBe(
      'Must be a whole number'
    );
    // An emptied number input arrives as '' rather than 0, so it is refused
    // instead of silently saving a number nobody typed.
    expect(validateFieldValue(ROUTE_TIMEOUT, '')).not.toBeNull();
    expect(validateFieldValue(COST_SCALE, 2 ** 53)).not.toBeNull();
  });

  it('accepts the whole integer range up to the 1e12 ceiling', () => {
    // A double holds 1e12 exactly; the guard is only against what is past 2^53.
    expect(validateFieldValue(COST_SCALE, 1_000_000_000_000)).toBeNull();
    expect(validateFieldValue(COST_SCALE, 1)).toBeNull();
    expect(validateFieldValue(COST_SCALE, 0)).not.toBeNull();
  });

  it('bounds a duration without normalising its spelling', () => {
    expect(validateFieldValue(CLEANUP, '5m')).toBeNull();
    expect(validateFieldValue(CLEANUP, '10s')).toBe(
      'Must be between 30s and 1h'
    );
    expect(validateFieldValue(CLEANUP, 'soon')).toBe(
      'Must be a duration such as "5m"'
    );
  });

  it('bounds a quantity and refuses one that is not positive', () => {
    expect(validateFieldValue(CPU_REQUEST, '500m')).toBeNull();
    expect(validateFieldValue(CPU_REQUEST, '10m')).toBe(
      'Must be between 50m and 4'
    );
    expect(validateFieldValue(CPU_REQUEST, '8')).not.toBeNull();
    // Zero is legal to Kubernetes and meaningless for a gateway; a zero limit
    // would mean "no limit", which the ceiling assumes away.
    expect(validateFieldValue(CPU_REQUEST, '0')).toBe(
      'Must be greater than zero'
    );
    expect(validateFieldValue(CPU_REQUEST, 'lots')).toBe(
      'Must be a quantity such as "500m" or "512Mi"'
    );
  });

  it('counts the string field in code points, not bytes', () => {
    const ascii = 'a'.repeat(256);
    expect(validateFieldValue(ERROR_MESSAGE, ascii)).toBeNull();
    expect(validateFieldValue(ERROR_MESSAGE, `${ascii}a`)).toBe(
      'Must be between 1 and 256 characters'
    );

    // 256 astral characters are 512 UTF-16 units and 1024 bytes, and are 256
    // characters to the person who typed them.
    const astral = '\u{1F600}'.repeat(256);
    expect(astral.length).toBe(512);
    expect(validateFieldValue(ERROR_MESSAGE, astral)).toBeNull();
  });

  it('refuses an empty value below the declared minimum', () => {
    expect(validateFieldValue(ERROR_MESSAGE, '')).toBe(
      'Must be between 1 and 256 characters'
    );
  });

  it('refuses the characters the values document cannot carry', () => {
    // Built from char codes rather than written literally: these are exactly
    // the characters that would be invisible in a source file.
    const nul = String.fromCharCode(0);
    const verticalTab = String.fromCharCode(11);
    const escape = String.fromCharCode(27);
    const del = String.fromCharCode(127);
    const nextLine = String.fromCharCode(0x85);
    const lineSeparator = String.fromCharCode(0x2028);
    const paragraphSeparator = String.fromCharCode(0x2029);
    const refused =
      'Must not contain control characters or line separators';

    for (const character of [
      nul,
      verticalTab,
      escape,
      del,
      nextLine,
      lineSeparator,
      paragraphSeparator,
    ]) {
      expect(validateFieldValue(ERROR_MESSAGE, `a${character}b`)).toBe(refused);
    }
  });

  it('holds text to one line, in any script', () => {
    expect(validateFieldValue(ERROR_MESSAGE, '認証に失敗しました')).toBeNull();
    for (const value of ['a\tb', 'a\nb', 'a\rb']) {
      expect(validateFieldValue(ERROR_MESSAGE, value)).toBe(
        'Must be one line, without tabs'
      );
    }
  });

  it('refuses a non-string for the string field', () => {
    expect(validateFieldValue(ERROR_MESSAGE, 42)).toBe(
      'Must be a string'
    );
  });
});

const configuration = (
  values: Record<string, unknown>
): GatewayConfiguration => ({
  constraints: [
    {
      message:
        'the controller memory request must not exceed the controller memory limit',
      path: MEMORY_REQUEST.path,
      than: MEMORY_LIMIT.path,
      type: 'notGreaterThan',
    },
  ],
  editable: [
    LOG_LEVEL,
    ROUTE_TIMEOUT,
    CPU_REQUEST,
    MEMORY_REQUEST,
    MEMORY_LIMIT,
    ERROR_MESSAGE,
  ],
  id: 'wc-org-development-apip-default-gw',
  status: { phase: 'healthy' },
  values,
});

describe('validateForm', () => {
  const stored = {
    [MEMORY_LIMIT.path]: '512Mi',
    [MEMORY_REQUEST.path]: '256Mi',
    [ROUTE_TIMEOUT.path]: 60000,
  };

  it('reports nothing for an empty patch', () => {
    expect(validateForm(configuration(stored), {})).toEqual({});
  });

  it('refuses a path the response did not list', () => {
    const errors = validateForm(configuration(stored), { 'gateway.nope': 'x' });
    expect(errors['gateway.nope']).toBe(
      'gateway.nope is not an editable gateway setting'
    );
  });

  it('catches lowering only the limit, against the STORED request', () => {
    // 200Mi is inside the limit's own 128Mi–8Gi bounds, so per-field validation
    // accepts it. It is refused because the document the write would produce has
    // the stored 256Mi request above the new limit — which is what the server
    // checks, and what the kubelet would otherwise fail asynchronously long
    // after the 200.
    const errors = validateForm(configuration(stored), {
      [MEMORY_LIMIT.path]: '200Mi',
    });
    expect(errors[MEMORY_LIMIT.path]).toBe(
      'the controller memory request must not exceed the controller memory limit'
    );
    // On the edited field, not on the request the user never touched.
    expect(errors[MEMORY_REQUEST.path]).toBeUndefined();
  });

  it('accepts lowering both sides together', () => {
    expect(
      validateForm(configuration(stored), {
        [MEMORY_LIMIT.path]: '200Mi',
        [MEMORY_REQUEST.path]: '128Mi',
      })
    ).toEqual({});
  });

  it('compares canonicalized spellings rather than text', () => {
    // request 1024Mi === limit 1Gi, so equal is allowed — `notGreaterThan`.
    expect(
      validateForm(configuration(stored), {
        [MEMORY_LIMIT.path]: '1Gi',
        [MEMORY_REQUEST.path]: '1024Mi',
      })
    ).toEqual({});
  });

  it('skips a constraint whose other side the document does not carry', () => {
    // The missing side falls back to the chart's own default at render time, so
    // there is nothing to compare and nothing to refuse.
    const errors = validateForm(
      configuration({ [MEMORY_REQUEST.path]: '256Mi' }),
      { [MEMORY_REQUEST.path]: '8Gi' }
    );
    expect(errors).toEqual({});
  });

  it('does not run constraints while a field is individually malformed', () => {
    // Comparing against a value already known to be nonsense says nothing, so
    // the only message is the field's own.
    const errors = validateForm(configuration(stored), {
      [MEMORY_LIMIT.path]: 'not-a-quantity',
    });
    expect(Object.keys(errors)).toEqual([MEMORY_LIMIT.path]);
    expect(errors[MEMORY_LIMIT.path]).toContain('Must be a quantity');
  });
  it('names the compared field by its label when the platform sends no message', () => {
    // The response usually carries its own `message`; when it does not, the
    // fallback must still be readable under a field, which means the OTHER
    // field's label rather than its path.
    const config = configuration({
      [MEMORY_LIMIT.path]: '256Mi',
      [MEMORY_REQUEST.path]: '256Mi',
    });
    const errors = validateForm(
      {
        ...config,
        constraints: [
          {
            path: MEMORY_REQUEST.path,
            than: MEMORY_LIMIT.path,
            type: 'notGreaterThan',
          },
        ],
      },
      { [MEMORY_REQUEST.path]: '512Mi' }
    );

    expect(errors[MEMORY_REQUEST.path]).toBe(
      'Must not exceed Gateway controller memory limit'
    );
  });
});

describe('withoutPathPrefix', () => {
  const PATH = 'gateway.config.policy_configurations.ratelimit_v1.enabled';

  it('drops the leading path and opens the remainder with a capital', () => {
    expect(withoutPathPrefix(`${PATH} must be true or false`, PATH)).toBe(
      'Must be true or false'
    );
  });

  it('leaves a message that does not begin with the path alone', () => {
    const message = 'The gateway is still applying an earlier change.';
    expect(withoutPathPrefix(message, PATH)).toBe(message);
  });

  it('keeps a message that is nothing but the path', () => {
    // Stripping would leave an empty helper line under the field, which says
    // less than the odd-looking path does.
    expect(withoutPathPrefix(PATH, PATH)).toBe(PATH);
  });
});


describe('fieldForServerMessage', () => {
  const paths = [
    'gateway.config_toml',
    'gateway.config.router.upstream.timeouts.route_timeout_ms',
    'gateway.controller.deployment.replicaCount',
  ];

  it('attaches a field-level message to the field it names', () => {
    expect(
      fieldForServerMessage(
        'gateway.controller.deployment.replicaCount must be between 1 and 5',
        paths
      )
    ).toBe('gateway.controller.deployment.replicaCount');
  });

  it('prefers the longest matching path', () => {
    expect(
      fieldForServerMessage('gateway.config_toml.inner must be a string', [
        'gateway.config_toml',
        'gateway.config_toml.inner',
      ])
    ).toBe('gateway.config_toml.inner');
  });

  it('returns null for a message that names no field', () => {
    expect(
      fieldForServerMessage(
        'the controller CPU request must not exceed the controller CPU limit',
        paths
      )
    ).toBeNull();
  });
});

describe('fieldForLabelledMessage', () => {
  const fields = [
    { path: 'gateway.config.router.http_listener.server_header_value', label: 'Server header value' },
    { path: 'gateway.config.router.http_listener.server_header', label: 'Server header' },
    { path: 'gateway.config.policy_configurations.jwtauth_v1.errormessage', label: 'Error message' },
    { path: 'gateway.config.router.access_logs.enabled' },
  ];

  it('attaches a message to the field whose label it begins with', () => {
    expect(fieldForLabelledMessage('Error message must not contain "{{"', fields)).toEqual({
      path: 'gateway.config.policy_configurations.jwtauth_v1.errormessage',
      label: 'Error message',
    });
  });

  it('prefers the longest matching label', () => {
    expect(
      fieldForLabelledMessage('Server header value must not contain "{{"', fields)
    ).toEqual({
      path: 'gateway.config.router.http_listener.server_header_value',
      label: 'Server header value',
    });
  });

  it('matches a label only as a whole word', () => {
    expect(
      fieldForLabelledMessage('Error messages could not be delivered', fields)
    ).toBeNull();
  });

  it('returns null when two fields share the label', () => {
    expect(
      fieldForLabelledMessage('Error message must not contain "{{"', [
        ...fields,
        { path: 'gateway.config.policy_configurations.other_v1.errormessage', label: 'Error message' },
      ])
    ).toBeNull();
  });

  it('returns null for a message that names no field', () => {
    expect(
      fieldForLabelledMessage('The gateway is still applying an earlier change.', fields)
    ).toBeNull();
  });
});
