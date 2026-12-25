/*
 * Copyright (c) 2024-2026, Choreo Labs LLC. (https://choreolabs.com).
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
 * KIND, either express or implied. See the License for the
 * specific language governing permissions and limitations
 * under the License.
 */
 
const Handlebars = require('handlebars');
const { config } = require('../config/configLoader');
const { renderPublisherMarkdown } = require('../utils/publisherContent');
const orgDao = require('../dao/organizationDao');
const apiDao = require('../dao/apiDao');
const apiFileDao = require('../dao/apiFileDao');
const constants = require('../utils/constants');
const orgContext = require('../utils/orgContext');
const apiMetadataService = require('../services/apiMetadataService');
const util = require('../utils/util');
const { startPagePartials, readThemePartials } = require('../utils/pagePartials');
const { renderStoredTemplate, storedPartial } = require('../utils/storedTemplates');
const { validationResult } = require('express-validator');
const logger = require('../config/logger');

const registerPartials = async (req, res, next) => {

  const rules = util.validateRequestParameters();
  for (let validation of rules) {
    await validation.run(req);
  }
  const errors = validationResult(req);
  if (!errors.isEmpty()) {
    return res.status(400).json(util.getErrors(errors));
  }
  // The full set of defaults first, so no partial is missing.
  const partials = startPagePartials(req);
  if (config.designMode?.enabled) {
    // Then the designer's custom files.
    Object.assign(partials, readThemePartials(config.designMode.pathToLayout));
  } else {
    let matchURL = req.originalUrl;
    if (req.session.returnTo) {
      matchURL = req.session.returnTo;
    }
    // matchURL carries the portal's BASE_PATH mount prefix; the org-settings regex below
    // is written against the bare page path (/{org}/settings), so strip the prefix first —
    // otherwise "/api-portal/{org}/settings" fails the `^/[^/]+/settings` test and the
    // settings page renders without its chrome partials.
    if (matchURL.startsWith(constants.ROUTE.BASE_PATH + '/') || matchURL === constants.ROUTE.BASE_PATH) {
      matchURL = matchURL.slice(constants.ROUTE.BASE_PATH.length) || '/';
    }
    try {
      
      // Org-scoped settings page (/:orgName/settings) has no view segment. It renders the
      // chrome (sidebar/header/footer) of the view it falls back to.
      const isOrgSettings = req.params.orgName && req.params.orgName !== "portal"
        && !req.params.viewName && /^\/[^/]+\/settings(?:[/?#]|$)/i.test(matchURL);
      const isNonConfigure = req.params.orgName && req.params.orgName !== "portal"
        && req.params.viewName;

      if (isNonConfigure || isOrgSettings) {
        // The org-scoped settings route carries no view segment. registerPartialsFromAPI
        // reads req.params.viewName to look up the view's own partials, so fill it from the
        // resolved fallback view rather than a hardcoded 'default', which may since have
        // been renamed or deleted.
        if (isOrgSettings && !req.params.viewName) {
          req.params.viewName = await orgContext.getFallbackViewHandle(req.orgId);
        }
        // orgGuard has already matched req.params.orgName against the configured
        // handle and resolved req.orgId, so reuse it rather than looking the same
        // organization up again on every page render.
        const orgId = req.orgId || await orgDao.getId(req.params.orgName);
        await registerPartialsFromAPI(req, orgId, partials);

        if (isNonConfigure) {
          // Agent pages read their landing page and documents as Markdown, so an uploaded
          // template is never registered for them.
          const isAgentPage = /\/views\/[^/]+\/agents?(\/|$)/.test(req.originalUrl.split('?')[0]);
          //register doc page partials
          if (isAgentPage) {
            // Agent pages: no uploaded partials.
          } else if (req.originalUrl.includes(constants.ROUTE.API_DOCS_PATH) && req.params.docType && req.params.docName) {
            await registerDocsPageContent(req, orgId, partials);
          } else if (req.originalUrl.includes(constants.ROUTE.API_LANDING_PAGE_PATH)) {
            await registerAPILandingContent(req, orgId, partials);
          }
        }
      }
    } catch (error) {
      logger.error('Error while loading organization', { 
        error: error.message, 
        stack: error.stack,
        orgName: req.params.orgName,
        operation: 'registerPartials'
      });
      if (error.message === "Organization not found") {
        // orgGuard rejects a non-local organization before this runs, so reaching
        // here means the *configured* organization is missing from the database —
        // a server-side fault, not a bad URL. Redirecting to '/' would bounce
        // straight back into this same organization's portal and loop.
        const misconfigured = new Error('Internal Server Error');
        misconfigured.status = 500;
        return next(misconfigured);
      }
      if (error.message === "API not found") {
        const notFound = new Error('API not found');
        notFound.status = 404;
        return next(notFound);
      }
      // Partial resolution reads per-view content, so a URL naming a view that
      // doesn't exist surfaces here as a CustomError(404) — before any page
      // controller runs. That status lives on `statusCode`, which the central
      // handler doesn't read, so without this it rendered the 500 "Oops!" page
      // instead of "Page not found". `return` matters too: falling through to
      // the next() below would call next twice on the same request.
      error.status = util.pageErrorStatus(error);
      return next(error);
    }
  }
  next();
};

const registerPartialsFromAPI = async (req, orgId, partials) => {

  const viewName = req.params.viewName;

  const storedFiles = await orgDao.getContent({
    orgId: orgId,
    fileType: 'partial',
    viewName: viewName
  });
  // A theme can have two files of the same name, so keep the default ones apart.
  const defaultPartials = { ...partials };
  storedFiles.forEach(file => {
    const partialName = file.file_name.split(".")[0];
    if (constants.CUSTOMIZABLE_FILES.includes(partialName)) {
      partials[partialName] = storedPartial(
        partialName,
        file.file_content.toString(constants.CHARSET_UTF8),
        () => defaultPartials[partialName] ?? '',
        (error) => logger.warn('Theme partial could not be rendered, using the default one', {
          orgId, viewName, partial: partialName, error: error.message
        }));
    }
  });
};

async function registerAPILandingContent(req, orgId, partials) {

  const apiHandle = req.params.apiHandle;
  // Scoped to the view in the URL, matching the controllers that render these partials:
  // otherwise this middleware would happily register the landing content of an artifact
  // the view excludes, before the controller's own check ran.
  const apiId = await apiDao.getIdInView(orgId, apiHandle, req.params.viewName, { excludeType: constants.API_TYPE.AGENT });
  if (apiId === undefined || apiId === null) {
    throw new Error("API not found");
  }
  //fetch markdown content for API if exists
  const markdownResponse = await apiFileDao.get(constants.FILE_NAME.API_MD_CONTENT_FILE_NAME, constants.DOC_TYPES.API_LANDING, orgId, apiId);
  const markdownContent = markdownResponse !== null ? markdownResponse.file_content.toString("utf8") : "";
  const markdownHtml = renderPublisherMarkdown(markdownContent);

  let metaData = await apiMetadataService.getMetadataFromDB(orgId, apiId);
  if (metaData !== "") {
    const data = metaData ? JSON.stringify(metaData) : {};
    metaData = JSON.parse(data);
    //replace image urls
    let images = metaData.apiImageMetadata;
    for (const key in images) {
      images[key] = `${req.protocol}://${req.get('host')}${util.apiImageUrl(orgId, metaData, images[key])}`;
    }
  }
  //if hbs content available for API, render the hbs page
  let additionalAPIContentResponse = await apiFileDao.get(constants.FILE_NAME.API_HBS_CONTENT_FILE_NAME, constants.DOC_TYPES.API_LANDING, orgId, apiId);
  if (additionalAPIContentResponse !== null) {
    // Use the rendered HTML as the partial.
    let contentHtml = '';
    try {
      contentHtml = renderStoredTemplate(additionalAPIContentResponse.file_content.toString("utf8"), {
        apiContent: markdownHtml,
        apiMetadata: metaData
      }, { partials });
    } catch (error) {
      logger.warn('API landing page content could not be rendered', { orgId, apiId, error: error.message });
    }
    partials[constants.FILE_NAME.API_CONTENT_PARTIAL_NAME] = () => contentHtml;
  }

}

async function registerDocsPageContent(req, orgId, partials) {

  const { orgName, apiHandle, viewName, docType } = req.params;
  const docName = util.docNameParam(req);
  const apiId = await apiDao.getIdInView(orgId, apiHandle, viewName, { excludeType: constants.API_TYPE.AGENT });
  if (apiId === undefined || apiId === null) {
    throw new Error("API not found");
  }
  const docContentResponse = await apiFileDao.getDocByName(constants.DOC_TYPES.DOC_ID + docType, docName + ".md", orgId, apiId);
  if (docContentResponse === null) {
    // No document of that name: keep the default api-doc partial.
    return;
  }
  const markdownHtml = renderPublisherMarkdown(docContentResponse.file_content.toString("utf8"));
  const apiMetadata = await apiDao.get(orgId, apiId);
  let apiType = apiMetadata[0].type;
  let baseUrl;

  if (apiType === constants.API_TYPE.MCP) {
    baseUrl = constants.ROUTE.BASE_PATH + '/' + orgName + '/views/' + viewName + "/mcp/" + apiHandle;
  } else {
    baseUrl = constants.ROUTE.BASE_PATH + '/' + orgName + '/views/' + viewName + "/api/" + apiHandle;
  }

  // Use the rendered HTML as the partial.
  const docHtml = Handlebars.compile(partials[constants.FILE_NAME.API_DOC_PARTIAL_NAME])({
    baseUrl: baseUrl,
    apiMD: markdownHtml
  }, { partials });
  partials[constants.FILE_NAME.API_DOC_PARTIAL_NAME] = () => docHtml;
}

module.exports = registerPartials;

