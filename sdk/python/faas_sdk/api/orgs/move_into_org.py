from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.org_move_request import OrgMoveRequest
from ...models.org_move_response import OrgMoveResponse
from ...models.problem import Problem
from ...types import Response


def _get_kwargs(
    slug: str,
    *,
    body: OrgMoveRequest,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/orgs/{slug}/moves".format(
            slug=quote(str(slug), safe=""),
        ),
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> OrgMoveResponse | Problem | None:
    if response.status_code == 200:
        response_200 = OrgMoveResponse.from_dict(response.json())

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

    if response.status_code == 409:
        response_409 = Problem.from_dict(response.json())

        return response_409

    if response.status_code == 429:
        response_429 = Problem.from_dict(response.json())

        return response_429

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[OrgMoveResponse | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    body: OrgMoveRequest,
) -> Response[OrgMoveResponse | Problem]:
    """Move a project or a standalone app into this organization.

     Moves a project with every app in it, or one app that is not in a
    project, from `from_org` into `{slug}`, with the managed PostgreSQL
    databases and caches bound only to those apps. The caller must be an owner
    or admin of both organizations and needs a signed-in browser session
    with a recent sign-in; an API key gets `browser_session_required`.
    The target plan must fit the moved apps. Storage namespaces, secrets
    and usage history keep their values: usage before the move stays
    with `from_org`. A personal account only takes apps created under
    it. Moving back is the undo: send the same request with the
    organizations swapped. Released per organization; while it is off
    the route answers 404.

    Args:
        slug (str):
        body (OrgMoveRequest): POST /v1/orgs/{slug}/moves body.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[OrgMoveResponse | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        body=body,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    body: OrgMoveRequest,
) -> OrgMoveResponse | Problem | None:
    """Move a project or a standalone app into this organization.

     Moves a project with every app in it, or one app that is not in a
    project, from `from_org` into `{slug}`, with the managed PostgreSQL
    databases and caches bound only to those apps. The caller must be an owner
    or admin of both organizations and needs a signed-in browser session
    with a recent sign-in; an API key gets `browser_session_required`.
    The target plan must fit the moved apps. Storage namespaces, secrets
    and usage history keep their values: usage before the move stays
    with `from_org`. A personal account only takes apps created under
    it. Moving back is the undo: send the same request with the
    organizations swapped. Released per organization; while it is off
    the route answers 404.

    Args:
        slug (str):
        body (OrgMoveRequest): POST /v1/orgs/{slug}/moves body.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        OrgMoveResponse | Problem
    """

    return sync_detailed(
        slug=slug,
        client=client,
        body=body,
    ).parsed


async def asyncio_detailed(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    body: OrgMoveRequest,
) -> Response[OrgMoveResponse | Problem]:
    """Move a project or a standalone app into this organization.

     Moves a project with every app in it, or one app that is not in a
    project, from `from_org` into `{slug}`, with the managed PostgreSQL
    databases and caches bound only to those apps. The caller must be an owner
    or admin of both organizations and needs a signed-in browser session
    with a recent sign-in; an API key gets `browser_session_required`.
    The target plan must fit the moved apps. Storage namespaces, secrets
    and usage history keep their values: usage before the move stays
    with `from_org`. A personal account only takes apps created under
    it. Moving back is the undo: send the same request with the
    organizations swapped. Released per organization; while it is off
    the route answers 404.

    Args:
        slug (str):
        body (OrgMoveRequest): POST /v1/orgs/{slug}/moves body.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[OrgMoveResponse | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        body=body,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    body: OrgMoveRequest,
) -> OrgMoveResponse | Problem | None:
    """Move a project or a standalone app into this organization.

     Moves a project with every app in it, or one app that is not in a
    project, from `from_org` into `{slug}`, with the managed PostgreSQL
    databases and caches bound only to those apps. The caller must be an owner
    or admin of both organizations and needs a signed-in browser session
    with a recent sign-in; an API key gets `browser_session_required`.
    The target plan must fit the moved apps. Storage namespaces, secrets
    and usage history keep their values: usage before the move stays
    with `from_org`. A personal account only takes apps created under
    it. Moving back is the undo: send the same request with the
    organizations swapped. Released per organization; while it is off
    the route answers 404.

    Args:
        slug (str):
        body (OrgMoveRequest): POST /v1/orgs/{slug}/moves body.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        OrgMoveResponse | Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            client=client,
            body=body,
        )
    ).parsed
