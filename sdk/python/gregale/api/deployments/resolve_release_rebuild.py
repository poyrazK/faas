from http import HTTPStatus
from typing import Any
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.preview_release_lookup import PreviewReleaseLookup
from ...models.problem import Problem
from ...models.release_rebuild_lookup import ReleaseRebuildLookup
from ...types import UNSET, Response, Unset


def _get_kwargs(
    *,
    url_query: str | Unset = UNSET,
    repo: str | Unset = UNSET,
    commit_sha: str | Unset = UNSET,
    app: str | Unset = UNSET,
    deployment_id: UUID | Unset = UNSET,
    build_id: UUID | Unset = UNSET,
    after_seq: str | Unset = UNSET,
    rebuild_id: UUID | Unset = UNSET,
    app_id: list[UUID] | Unset = UNSET,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    params["url"] = url_query

    params["repo"] = repo

    params["commit_sha"] = commit_sha

    params["app"] = app

    json_deployment_id: str | Unset = UNSET
    if not isinstance(deployment_id, Unset):
        json_deployment_id = str(deployment_id)
    params["deployment_id"] = json_deployment_id

    json_build_id: str | Unset = UNSET
    if not isinstance(build_id, Unset):
        json_build_id = str(build_id)
    params["build_id"] = json_build_id

    params["after_seq"] = after_seq

    json_rebuild_id: str | Unset = UNSET
    if not isinstance(rebuild_id, Unset):
        json_rebuild_id = str(rebuild_id)
    params["rebuild_id"] = json_rebuild_id

    json_app_id: list[str] | Unset = UNSET
    if not isinstance(app_id, Unset):
        json_app_id = []
        for app_id_item_data in app_id:
            app_id_item = str(app_id_item_data)
            json_app_id.append(app_id_item)

    params["app_id"] = json_app_id

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/releases/rebuild-lookup",
        "params": params,
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> PreviewReleaseLookup | ReleaseRebuildLookup | Problem | None:
    if response.status_code == 200:

        def _parse_response_200(data: object) -> PreviewReleaseLookup | ReleaseRebuildLookup:
            try:
                if not isinstance(data, dict):
                    raise TypeError()
                response_200_type_0 = ReleaseRebuildLookup.from_dict(data)

                return response_200_type_0
            except (TypeError, ValueError, AttributeError, KeyError):
                pass
            if not isinstance(data, dict):
                raise TypeError()
            response_200_type_1 = PreviewReleaseLookup.from_dict(data)

            return response_200_type_1

        response_200 = _parse_response_200(response.json())

        return response_200

    if response.status_code == 400:
        response_400 = Problem.from_dict(response.json())

        return response_400

    if response.status_code == 401:
        response_401 = Problem.from_dict(response.json())

        return response_401

    if response.status_code == 403:
        response_403 = Problem.from_dict(response.json())

        return response_403

    if response.status_code == 404:
        response_404 = Problem.from_dict(response.json())

        return response_404

    if response.status_code == 429:
        response_429 = Problem.from_dict(response.json())

        return response_429

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[PreviewReleaseLookup | ReleaseRebuildLookup | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    *,
    client: AuthenticatedClient | Client,
    url_query: str | Unset = UNSET,
    repo: str | Unset = UNSET,
    commit_sha: str | Unset = UNSET,
    app: str | Unset = UNSET,
    deployment_id: UUID | Unset = UNSET,
    build_id: UUID | Unset = UNSET,
    after_seq: str | Unset = UNSET,
    rebuild_id: UUID | Unset = UNSET,
    app_id: list[UUID] | Unset = UNSET,
) -> Response[PreviewReleaseLookup | ReleaseRebuildLookup | Problem]:
    """Open an exact PR preview or find saved rebuilds.

     Supply either url or both repo and commit_sha. A preview deployment link returns the authorized
    preview and its stored evidence. A GitHub pull request or rebuild link returns app-authorized
    rebuild choices; supply an offered rebuild_id to select one against that link. Commit lookup can be
    narrowed by app or deployment_id. When an exact preview is selected, supply both build_id and
    after_seq to resume its build output.

    Args:
        url_query (str | Unset):
        repo (str | Unset):
        commit_sha (str | Unset):
        app (str | Unset):
        deployment_id (UUID | Unset):
        build_id (UUID | Unset):
        after_seq (str | Unset):
        rebuild_id (UUID | Unset):
        app_id (list[UUID] | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[PreviewReleaseLookup | ReleaseRebuildLookup | Problem]
    """

    kwargs = _get_kwargs(
        url_query=url_query,
        repo=repo,
        commit_sha=commit_sha,
        app=app,
        deployment_id=deployment_id,
        build_id=build_id,
        after_seq=after_seq,
        rebuild_id=rebuild_id,
        app_id=app_id,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    *,
    client: AuthenticatedClient | Client,
    url_query: str | Unset = UNSET,
    repo: str | Unset = UNSET,
    commit_sha: str | Unset = UNSET,
    app: str | Unset = UNSET,
    deployment_id: UUID | Unset = UNSET,
    build_id: UUID | Unset = UNSET,
    after_seq: str | Unset = UNSET,
    rebuild_id: UUID | Unset = UNSET,
    app_id: list[UUID] | Unset = UNSET,
) -> PreviewReleaseLookup | ReleaseRebuildLookup | Problem | None:
    """Open an exact PR preview or find saved rebuilds.

     Supply either url or both repo and commit_sha. A preview deployment link returns the authorized
    preview and its stored evidence. A GitHub pull request or rebuild link returns app-authorized
    rebuild choices; supply an offered rebuild_id to select one against that link. Commit lookup can be
    narrowed by app or deployment_id. When an exact preview is selected, supply both build_id and
    after_seq to resume its build output.

    Args:
        url_query (str | Unset):
        repo (str | Unset):
        commit_sha (str | Unset):
        app (str | Unset):
        deployment_id (UUID | Unset):
        build_id (UUID | Unset):
        after_seq (str | Unset):
        rebuild_id (UUID | Unset):
        app_id (list[UUID] | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        PreviewReleaseLookup | ReleaseRebuildLookup | Problem
    """

    return sync_detailed(
        client=client,
        url_query=url_query,
        repo=repo,
        commit_sha=commit_sha,
        app=app,
        deployment_id=deployment_id,
        build_id=build_id,
        after_seq=after_seq,
        rebuild_id=rebuild_id,
        app_id=app_id,
    ).parsed


async def asyncio_detailed(
    *,
    client: AuthenticatedClient | Client,
    url_query: str | Unset = UNSET,
    repo: str | Unset = UNSET,
    commit_sha: str | Unset = UNSET,
    app: str | Unset = UNSET,
    deployment_id: UUID | Unset = UNSET,
    build_id: UUID | Unset = UNSET,
    after_seq: str | Unset = UNSET,
    rebuild_id: UUID | Unset = UNSET,
    app_id: list[UUID] | Unset = UNSET,
) -> Response[PreviewReleaseLookup | ReleaseRebuildLookup | Problem]:
    """Open an exact PR preview or find saved rebuilds.

     Supply either url or both repo and commit_sha. A preview deployment link returns the authorized
    preview and its stored evidence. A GitHub pull request or rebuild link returns app-authorized
    rebuild choices; supply an offered rebuild_id to select one against that link. Commit lookup can be
    narrowed by app or deployment_id. When an exact preview is selected, supply both build_id and
    after_seq to resume its build output.

    Args:
        url_query (str | Unset):
        repo (str | Unset):
        commit_sha (str | Unset):
        app (str | Unset):
        deployment_id (UUID | Unset):
        build_id (UUID | Unset):
        after_seq (str | Unset):
        rebuild_id (UUID | Unset):
        app_id (list[UUID] | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[PreviewReleaseLookup | ReleaseRebuildLookup | Problem]
    """

    kwargs = _get_kwargs(
        url_query=url_query,
        repo=repo,
        commit_sha=commit_sha,
        app=app,
        deployment_id=deployment_id,
        build_id=build_id,
        after_seq=after_seq,
        rebuild_id=rebuild_id,
        app_id=app_id,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    *,
    client: AuthenticatedClient | Client,
    url_query: str | Unset = UNSET,
    repo: str | Unset = UNSET,
    commit_sha: str | Unset = UNSET,
    app: str | Unset = UNSET,
    deployment_id: UUID | Unset = UNSET,
    build_id: UUID | Unset = UNSET,
    after_seq: str | Unset = UNSET,
    rebuild_id: UUID | Unset = UNSET,
    app_id: list[UUID] | Unset = UNSET,
) -> PreviewReleaseLookup | ReleaseRebuildLookup | Problem | None:
    """Open an exact PR preview or find saved rebuilds.

     Supply either url or both repo and commit_sha. A preview deployment link returns the authorized
    preview and its stored evidence. A GitHub pull request or rebuild link returns app-authorized
    rebuild choices; supply an offered rebuild_id to select one against that link. Commit lookup can be
    narrowed by app or deployment_id. When an exact preview is selected, supply both build_id and
    after_seq to resume its build output.

    Args:
        url_query (str | Unset):
        repo (str | Unset):
        commit_sha (str | Unset):
        app (str | Unset):
        deployment_id (UUID | Unset):
        build_id (UUID | Unset):
        after_seq (str | Unset):
        rebuild_id (UUID | Unset):
        app_id (list[UUID] | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        PreviewReleaseLookup | ReleaseRebuildLookup | Problem
    """

    return (
        await asyncio_detailed(
            client=client,
            url_query=url_query,
            repo=repo,
            commit_sha=commit_sha,
            app=app,
            deployment_id=deployment_id,
            build_id=build_id,
            after_seq=after_seq,
            rebuild_id=rebuild_id,
            app_id=app_id,
        )
    ).parsed
