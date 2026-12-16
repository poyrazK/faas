from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.org_convert_request import OrgConvertRequest
from ...models.org_convert_response import OrgConvertResponse
from ...models.problem import Problem
from ...types import UNSET, Response, Unset


def _get_kwargs(
    slug: str,
    *,
    body: OrgConvertRequest | Unset = UNSET,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/orgs/{slug}/convert".format(
            slug=quote(str(slug), safe=""),
        ),
    }

    if not isinstance(body, Unset):
        _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> OrgConvertResponse | Problem | None:
    if response.status_code == 200:
        response_200 = OrgConvertResponse.from_dict(response.json())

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
) -> Response[OrgConvertResponse | Problem]:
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
    body: OrgConvertRequest | Unset = UNSET,
) -> Response[OrgConvertResponse | Problem]:
    """Convert an organization to your personal account.

     Moves every project, with its apps, and every app outside a project
    from `{slug}` into the caller's personal account in one step, then
    deletes `{slug}`. Only an organization whose one active member is the
    caller, an owner, converts. Databases, caches, domains, crons, queues,
    buckets, alert rules, secrets and environment variables bound to the
    apps move with them. The organization's API keys and pending
    invitations are revoked; its subscription ends at the end of the
    billing period and usage so far stays with it. The personal plan must
    fit everything that moves. Needs a signed-in browser session with a
    recent sign-in; an API key gets `browser_session_required`. With
    `dry_run` nothing changes and the answer lists what would move.
    Released per organization; while it is off the route answers 404.

    Args:
        slug (str):
        body (OrgConvertRequest | Unset): Options for converting an organization to a personal
            account.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[OrgConvertResponse | Problem]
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
    body: OrgConvertRequest | Unset = UNSET,
) -> OrgConvertResponse | Problem | None:
    """Convert an organization to your personal account.

     Moves every project, with its apps, and every app outside a project
    from `{slug}` into the caller's personal account in one step, then
    deletes `{slug}`. Only an organization whose one active member is the
    caller, an owner, converts. Databases, caches, domains, crons, queues,
    buckets, alert rules, secrets and environment variables bound to the
    apps move with them. The organization's API keys and pending
    invitations are revoked; its subscription ends at the end of the
    billing period and usage so far stays with it. The personal plan must
    fit everything that moves. Needs a signed-in browser session with a
    recent sign-in; an API key gets `browser_session_required`. With
    `dry_run` nothing changes and the answer lists what would move.
    Released per organization; while it is off the route answers 404.

    Args:
        slug (str):
        body (OrgConvertRequest | Unset): Options for converting an organization to a personal
            account.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        OrgConvertResponse | Problem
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
    body: OrgConvertRequest | Unset = UNSET,
) -> Response[OrgConvertResponse | Problem]:
    """Convert an organization to your personal account.

     Moves every project, with its apps, and every app outside a project
    from `{slug}` into the caller's personal account in one step, then
    deletes `{slug}`. Only an organization whose one active member is the
    caller, an owner, converts. Databases, caches, domains, crons, queues,
    buckets, alert rules, secrets and environment variables bound to the
    apps move with them. The organization's API keys and pending
    invitations are revoked; its subscription ends at the end of the
    billing period and usage so far stays with it. The personal plan must
    fit everything that moves. Needs a signed-in browser session with a
    recent sign-in; an API key gets `browser_session_required`. With
    `dry_run` nothing changes and the answer lists what would move.
    Released per organization; while it is off the route answers 404.

    Args:
        slug (str):
        body (OrgConvertRequest | Unset): Options for converting an organization to a personal
            account.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[OrgConvertResponse | Problem]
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
    body: OrgConvertRequest | Unset = UNSET,
) -> OrgConvertResponse | Problem | None:
    """Convert an organization to your personal account.

     Moves every project, with its apps, and every app outside a project
    from `{slug}` into the caller's personal account in one step, then
    deletes `{slug}`. Only an organization whose one active member is the
    caller, an owner, converts. Databases, caches, domains, crons, queues,
    buckets, alert rules, secrets and environment variables bound to the
    apps move with them. The organization's API keys and pending
    invitations are revoked; its subscription ends at the end of the
    billing period and usage so far stays with it. The personal plan must
    fit everything that moves. Needs a signed-in browser session with a
    recent sign-in; an API key gets `browser_session_required`. With
    `dry_run` nothing changes and the answer lists what would move.
    Released per organization; while it is off the route answers 404.

    Args:
        slug (str):
        body (OrgConvertRequest | Unset): Options for converting an organization to a personal
            account.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        OrgConvertResponse | Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            client=client,
            body=body,
        )
    ).parsed
