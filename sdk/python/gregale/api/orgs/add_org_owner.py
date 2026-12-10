from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.add_org_owner_request import AddOrgOwnerRequest
from ...models.org_member_response import OrgMemberResponse
from ...models.problem import Problem
from ...types import Response


def _get_kwargs(
    slug: str,
    *,
    body: AddOrgOwnerRequest,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/orgs/{slug}/owners".format(
            slug=quote(str(slug), safe=""),
        ),
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> OrgMemberResponse | Problem | None:
    if response.status_code == 200:
        response_200 = OrgMemberResponse.from_dict(response.json())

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
) -> Response[OrgMemberResponse | Problem]:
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
    body: AddOrgOwnerRequest,
) -> Response[OrgMemberResponse | Problem]:
    """Make an active member another owner.

     Promotes `account_id` to owner. Owners are equal and nobody is
    demoted; the last owner cannot step down, leave or be removed
    (`org_last_owner`). Only an owner may call it, from a signed-in
    browser session (an API key gets `browser_session_required`) with
    step-up, or a recent sign-in for an account without two-factor.
    The member's account must be active. For a Free organization the
    member must have Free-organization ownership capacity. Every owner
    and the new owner are emailed. Answers 404 where adding owners is
    not available.

    Args:
        slug (str):
        body (AddOrgOwnerRequest): POST /v1/orgs/{slug}/owners body. The active member to make
            another owner.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[OrgMemberResponse | Problem]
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
    body: AddOrgOwnerRequest,
) -> OrgMemberResponse | Problem | None:
    """Make an active member another owner.

     Promotes `account_id` to owner. Owners are equal and nobody is
    demoted; the last owner cannot step down, leave or be removed
    (`org_last_owner`). Only an owner may call it, from a signed-in
    browser session (an API key gets `browser_session_required`) with
    step-up, or a recent sign-in for an account without two-factor.
    The member's account must be active. For a Free organization the
    member must have Free-organization ownership capacity. Every owner
    and the new owner are emailed. Answers 404 where adding owners is
    not available.

    Args:
        slug (str):
        body (AddOrgOwnerRequest): POST /v1/orgs/{slug}/owners body. The active member to make
            another owner.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        OrgMemberResponse | Problem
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
    body: AddOrgOwnerRequest,
) -> Response[OrgMemberResponse | Problem]:
    """Make an active member another owner.

     Promotes `account_id` to owner. Owners are equal and nobody is
    demoted; the last owner cannot step down, leave or be removed
    (`org_last_owner`). Only an owner may call it, from a signed-in
    browser session (an API key gets `browser_session_required`) with
    step-up, or a recent sign-in for an account without two-factor.
    The member's account must be active. For a Free organization the
    member must have Free-organization ownership capacity. Every owner
    and the new owner are emailed. Answers 404 where adding owners is
    not available.

    Args:
        slug (str):
        body (AddOrgOwnerRequest): POST /v1/orgs/{slug}/owners body. The active member to make
            another owner.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[OrgMemberResponse | Problem]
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
    body: AddOrgOwnerRequest,
) -> OrgMemberResponse | Problem | None:
    """Make an active member another owner.

     Promotes `account_id` to owner. Owners are equal and nobody is
    demoted; the last owner cannot step down, leave or be removed
    (`org_last_owner`). Only an owner may call it, from a signed-in
    browser session (an API key gets `browser_session_required`) with
    step-up, or a recent sign-in for an account without two-factor.
    The member's account must be active. For a Free organization the
    member must have Free-organization ownership capacity. Every owner
    and the new owner are emailed. Answers 404 where adding owners is
    not available.

    Args:
        slug (str):
        body (AddOrgOwnerRequest): POST /v1/orgs/{slug}/owners body. The active member to make
            another owner.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        OrgMemberResponse | Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            client=client,
            body=body,
        )
    ).parsed
