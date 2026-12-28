/*
 * Copyright (c) 2026, WSO2 LLC. (http://www.wso2.com) All Rights Reserved.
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
 * KIND, either express or implied. See the License for the
 * specific language governing permissions and limitations
 * under the License.
 */

'use strict';

const path = require('path');
const constants = require('./constants');

/**
 * Headers for a view (theme) asset. nosniff makes the browser keep the declared
 * type. An SVG can carry script, so it is sent as a download with a policy that
 * blocks script if it is opened directly; <img> tags and CSS still show it.
 * @param {import('express').Response} res
 * @param {string} contentType
 * @param {string} fileName
 */
function setAssetHeaders(res, contentType, fileName) {
    res.set(constants.MIME_TYPES.CONYEMT_TYPE, contentType);
    res.set('X-Content-Type-Options', 'nosniff');
    if (contentType === constants.MIME_TYPES.SVG) {
        res.set('Content-Security-Policy', "default-src 'none'; style-src 'unsafe-inline'; img-src data:; sandbox");
        res.attachment(path.basename(String(fileName || 'image.svg')));
    }
}

module.exports = { setAssetHeaders };
