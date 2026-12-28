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

import js from '@eslint/js';
import globals from 'globals';

export default [
    {
        // Not application source — generated output, vendored libs (which carry
        // their own eslint config), samples, and non-JS asset directories.
        ignores: [
            'node_modules/**',
            'target/**',
            'coverage/**',
            'libs/**',
            'samples/**',
            'distribution/**',
            'production/**',
            'resources/**',
            'docs/**',
            'database/**',
            'bin/**',
            // Vendored Stoplight Elements bundle, see its README.md.
            'src/scripts/stoplight-elements/**',
        ],
    },
    js.configs.recommended,
    {
        // Server-side application code, build tooling and unit-test helpers (Node.js, CommonJS).
        files: ['src/**/*.js', 'tools/**/*.js', 'test-support/**/*.js'],
        languageOptions: {
            ecmaVersion: 2023,
            sourceType: 'commonjs',
            globals: { ...globals.node },
        },
        rules: {
            'no-unused-vars': ['warn', { args: 'none', caughtErrors: 'none', varsIgnorePattern: '^_' }],
            'no-empty': ['error', { allowEmptyCatch: true }],
        },
    },
    {
        // Browser-side scripts served to the client. Their top-level functions
        // are invoked from Handlebars templates via inline handlers (onclick,
        // etc.), so they legitimately look "unused"; they also reference page
        // globals defined by sibling scripts and CDN libs (bootstrap, marked),
        // which the linter cannot resolve statically.
        files: ['src/scripts/**/*.js'],
        languageOptions: {
            ecmaVersion: 2023,
            sourceType: 'script',
            globals: { ...globals.browser },
        },
        rules: {
            'no-unused-vars': 'off',
            'no-undef': 'off',
            'no-empty': ['error', { allowEmptyCatch: true }],
        },
    },
];
