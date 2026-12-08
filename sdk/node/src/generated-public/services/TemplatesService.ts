/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { TemplateView } from '../models/TemplateView.js';
import type { CancelablePromise } from '../../generated/core/CancelablePromise.js';
import { OpenAPI } from '../../generated/core/OpenAPI.js';
import { request as __request } from '../../generated/core/request.js';
export class TemplatesService {
  protected static readonly clientConfig?: typeof OpenAPI;
  /**
   * Catalog of starter templates the dashboard wizard renders.
   * Cookie-session-authenticated (NOT API-key). The dashboard and
   * the CLI read the same template list.
   * Adding a template means a new entry
   * + the same category + description wiring here.
   *
   * Used by the dashboard's /dashboard/apps/new wizard to populate
   * the "Starting template" dropdown. The CLI's `gregale deploy
   * --template NAME` and `gregale init --template NAME` validators
   * reference the same source on the CLI side.
   *
   * @returns TemplateView Every available template with category + description.
   * @throws ApiError
   */
  public static listTemplates(): CancelablePromise<Array<TemplateView>> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/templates',
      errors: {
        401: `code: unauthorized`,
      },
    });
  }
  /**
   * Archive of a one-click starter, for the console to deploy.
   * Cookie-session-authenticated (NOT API-key), like the catalog.
   * Returns the tar.gz that `gregale deploy --template NAME` uploads. The console uploads it through
   * `POST /v1/uploads` when a starter's catalog row carries `deploy`.
   *
   * Only a listed starter with a `deploy` hint is served, and only while
   * the `one_click_starters` platform flag is on for the account. Any
   * other name answers 404 `not_found`.
   *
   * @returns binary The starter's source archive, one top-level directory named after the starter.
   * @throws ApiError
   */
  public static getTemplateArchive({
    name,
  }: {
    /**
     * The starter's name, as `GET /v1/templates` lists it.
     */
    name: string,
  }): CancelablePromise<Blob> {
    return __request(this?.clientConfig ?? OpenAPI, {
      responseType: 'blob',
      method: 'GET',
      url: '/v1/templates/{name}/archive',
      path: {
        'name': name,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
      },
    });
  }
}
