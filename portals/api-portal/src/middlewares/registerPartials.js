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
 
const path = require('path');
const fs = require('fs');
const exphbs = require('express-handlebars');
const { config } = require('../config/configLoader');
const { renderPublisherMarkdown } = require('../utils/publisherContent');
const orgDao = require('../dao/organizationDao');
const apiDao = require('../dao/apiDao');
const apiFileDao = require('../dao/apiFileDao');
const constants = require('../utils/constants');
const orgContext = require('../utils/orgContext');
const apiMetadataService = require('../services/apiMetadataService');
const util = require('../utils/util');
const { renderedPartial, templateOf } = require('../utils/handlebarsUtils');
const { renderStoredTemplate, storedPartial } = require('../utils/storedTemplates');
const { validationResult } = require('express-validator');
const logger = require('../config/logger');
const hbs = exphbs.create({});

const registerPartials = async (req, res, next) => {

  const rules = util.validateRequestParameters();
  for (let validation of rules) {
    await validation.run(req);
  }
  const errors = validationResult(req);
  if (!errors.isEmpty()) {
    return res.status(400).json(util.getErrors(errors));
  }
  registerInternalPartials(req);
  if (config.designMode?.enabled) {
    const baseUrl = constants.ROUTE.VIEWS_PATH + req.params.viewName;
    // Always load the full set of defaults first so no partial is missing
    await registerAllPartialsFromFile(baseUrl, req, './src/defaultContent');
    // Then override with the designer's custom files (skip if pathToLayout is already src/defaultContent)
    const layoutPath = path.resolve(config.designMode.pathToLayout);
    const defaultPath = path.resolve('./src/defaultContent');
    if (layoutPath !== defaultPath) {
      await registerAllPartialsFromFile(baseUrl, req, config.designMode.pathToLayout);
    }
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
      
      // Org-scoped settings page (/:orgName/settings) has no view segment, but still
      // renders the default-content chrome (sidebar/header/footer) and its own partials.
      // Register them against the default view's baseUrl.
      const isOrgSettings = req.params.orgName && req.params.orgName !== "portal"
        && !req.params.viewName && /^\/[^/]+\/settings(?:[/?#]|$)/i.test(matchURL);
      const isNonConfigure = req.params.orgName && req.params.orgName !== "portal"
        && req.params.viewName;

      if (isNonConfigure || isOrgSettings) {
        // The org-scoped settings route carries no view segment. Downstream partial
        // resolution (registerPartialsFromFile) reads req.params.viewName to look up
        // per-view custom overrides, and the chrome's baseUrl needs a view to link to —
        // so fill it from the resolved fallback view rather than a hardcoded 'default',
        // which would build sidebar links to a view that may since have been renamed or
        // deleted.
        if (isOrgSettings && !req.params.viewName) {
          req.params.viewName = await orgContext.getFallbackViewHandle(req.orgId);
        }
        const viewSegment = req.params.viewName || await orgContext.getFallbackViewHandle(req.orgId);
        const baseUrl = "/" + req.params.orgName + constants.ROUTE.VIEWS_PATH + viewSegment;
        await registerAllPartialsFromFile(baseUrl, req, './src/defaultContent');

        if (isNonConfigure) {
          // orgGuard has already matched req.params.orgName against the configured
          // handle and resolved req.orgId, so reuse it rather than looking the same
          // organization up again on every page render.
          const orgId = req.orgId || await orgDao.getId(req.params.orgName);
          await registerPartialsFromAPI(req, orgId);
          // Agent pages read their landing page and documents as Markdown, so an uploaded
          // template is never registered for them.
          const isAgentPage = /\/views\/[^/]+\/agents?(\/|$)/.test(req.originalUrl.split('?')[0]);
          //register doc page partials
          if (isAgentPage) {
            // Agent pages: no uploaded partials.
          } else if (req.originalUrl.includes(constants.ROUTE.API_DOCS_PATH) && req.params.docType && req.params.docName) {
            await registerDocsPageContent(req, orgId, {});
          } else if (req.originalUrl.includes(constants.ROUTE.API_LANDING_PAGE_PATH)) {
            await registerAPILandingContent(req, orgId, {});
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

const registerInternalPartials = async (req) => {

  const partialsDir = path.join(path.join(require.main.filename, '..', '/pages/partials'));
  const getDirectories = source =>
    fs.readdirSync(source, { withFileTypes: true })
      .filter(dirent => dirent.isDirectory())
      .map(dirent => path.join(source, dirent.name));

  const partialsDirs = [partialsDir, ...getDirectories(path.join(require.main.filename, '..', '/pages')).map(dir => path.join(dir, 'partials'))];
  for (const dir of partialsDirs) {
    if (fs.existsSync(dir)) {
      fs.readdirSync(dir).forEach(file => {
        if (file.endsWith('.hbs')) {
          const partialName = path.basename(file, '.hbs');
          const partialContent = fs.readFileSync(path.join(dir, file), 'utf8');
          hbs.handlebars.registerPartial(partialName, partialContent);
        }
      });
    }
  };
}

const registerAllPartialsFromFile = async (baseURL, req, filePrefix) => {

  // Use path.resolve so both relative ("./my-theme/") and absolute ("/abs/path/")
  // values of filePrefix work correctly.
  const base = (...parts) => path.resolve(process.cwd(), filePrefix, ...parts);

  await registerPartialsFromFile(baseURL, base("partials"), req);
  await registerPartialsFromFile(baseURL, base("pages", "home", "partials"), req);
  await registerPartialsFromFile(baseURL, base("pages", "api-landing", "partials"), req);
  await registerPartialsFromFile(baseURL, base("pages", "apis", "partials"), req);
  await registerPartialsFromFile(baseURL, base("pages", "docs", "partials"), req);
  await registerPartialsFromFile(baseURL, base("pages", "mcp", "partials"), req);
  await registerPartialsFromFile(baseURL, base("pages", "mcp-landing", "partials"), req);
  await registerPartialsFromFile(baseURL, base("pages", "agents", "partials"), req);
  await registerPartialsFromFile(baseURL, base("pages", "agent-landing", "partials"), req);
  await registerPartialsFromFile(baseURL, base("pages", "api-workflows", "partials"), req);
  await registerPartialsFromFile(baseURL, base("pages", "api-workflows", "detail", "partials"), req);
}

// Where the default theme keeps the partials that a theme can replace.
const CUSTOMIZABLE_PARTIAL_DIRS = ['partials', 'pages/home/partials', 'pages/apis/partials', 'pages/api-landing/partials'];

/** The default theme's template of a partial, or '' when it has none of that name. */
function defaultPartialSource(name) {
  const file = CUSTOMIZABLE_PARTIAL_DIRS
    .map((dir) => path.resolve('./src/defaultContent', dir, name + '.hbs'))
    .find((candidate) => fs.existsSync(candidate));
  return file ? fs.readFileSync(file, constants.CHARSET_UTF8) : '';
}

const registerPartialsFromAPI = async (req, orgId) => {

  const viewName = req.params.viewName;

  let partials = await orgDao.getContent({
    orgId: orgId,
    fileType: 'partial',
    viewName: viewName
  });
  let partialObject = {};
  partials.forEach(file => {
    let fileName = file.file_name.split(".")[0];
    let content = file.file_content.toString(constants.CHARSET_UTF8);
    partialObject[fileName] = content;
  });
  Object.keys(partialObject).forEach((partialName) => {
    if (constants.CUSTOMIZABLE_FILES.includes(partialName)) {
      hbs.handlebars.registerPartial(partialName, storedPartial(
        partialObject[partialName],
        () => defaultPartialSource(partialName),
        (error) => logger.warn('Theme partial could not be rendered, using the default one', {
          orgId, viewName, partial: partialName, error: error.message
        })));
    }
  });
};

async function registerAPILandingContent(req, orgId, partialObject) {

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
    let additionalAPIContent = additionalAPIContentResponse.file_content.toString("utf8");
    partialObject[constants.FILE_NAME.API_CONTENT_PARTIAL_NAME] = additionalAPIContent ? additionalAPIContent : "";
    // Register the rendered HTML as the partial.
    const contentTemplate = partialObject[constants.FILE_NAME.API_CONTENT_PARTIAL_NAME];
    let contentHtml = '';
    try {
      contentHtml = renderStoredTemplate(contentTemplate, {
        apiContent: markdownHtml,
        apiMetadata: metaData
      });
    } catch (error) {
      logger.warn('API landing page content could not be rendered', { orgId, apiId, error: error.message });
    }
    hbs.handlebars.partials[constants.FILE_NAME.API_CONTENT_PARTIAL_NAME] = renderedPartial(contentHtml, contentTemplate);
  }

}

async function registerDocsPageContent(req, orgId, partialObject) {

  const { orgName, apiHandle, viewName, docType } = req.params;
  const docName = util.docNameParam(req);
  const apiId = await apiDao.getIdInView(orgId, apiHandle, viewName, { excludeType: constants.API_TYPE.AGENT });
  if (apiId === undefined || apiId === null) {
    throw new Error("API not found");
  }
  let markdownHtml = "";
  const docContentResponse = await apiFileDao.getDocByName(constants.DOC_TYPES.DOC_ID + docType, docName + ".md", orgId, apiId);
  if (docContentResponse !== null) {
    const markdownContent = docContentResponse.file_content.toString("utf8");
    markdownHtml = renderPublisherMarkdown(markdownContent);
    partialObject[constants.FILE_NAME.API_DOC_PARTIAL_NAME] = templateOf(hbs.handlebars.partials[constants.FILE_NAME.API_DOC_PARTIAL_NAME]);
  }
  const apiMetadata = await apiDao.get(orgId, apiId);
  let apiType = apiMetadata[0].type;
  let baseUrl;

  if (apiType === constants.API_TYPE.MCP) {
    baseUrl = constants.ROUTE.BASE_PATH + '/' + orgName + '/views/' + viewName + "/mcp/" + apiHandle;
  } else {
    baseUrl = constants.ROUTE.BASE_PATH + '/' + orgName + '/views/' + viewName + "/api/" + apiHandle;
  }

  // No document of that name: leave the api-doc partial as it was registered from file.
  const docTemplate = partialObject[constants.FILE_NAME.API_DOC_PARTIAL_NAME];
  if (typeof docTemplate !== 'string') {
    return;
  }
  // Register the rendered HTML as the partial.
  hbs.handlebars.partials[constants.FILE_NAME.API_DOC_PARTIAL_NAME] = renderedPartial(
    hbs.handlebars.compile(docTemplate)({
      baseUrl: baseUrl,
      apiMD: markdownHtml
    }), docTemplate);
}

async function registerPartialsFromFile(baseURL, dir, req) {
  if (!dir || !fs.existsSync(dir)) return;
  const filenames = fs.readdirSync(dir);

  let orgId;
  if (req.params.orgName) {
    orgId = await orgDao.getId(req.params.orgName);
  }

  for (const filename of filenames) {
    if (filename.endsWith(".hbs")) {
      let name = filename.split(".hbs")[0];
      const template = fs.readFileSync(path.join(dir, filename), constants.CHARSET_UTF8);
      if (constants.CUSTOMIZABLE_FILES.includes(name) && orgId) {
        const content = await orgDao.getContent({ orgId: orgId, fileType: 'partial', viewName: req.params.viewName, fileName: name + '.hbs' });
        if (!(content)) {
          hbs.handlebars.registerPartial(name, template);
        }
      } else {
        hbs.handlebars.registerPartial(name, template);
      }
    }
  }
}

module.exports = registerPartials;

