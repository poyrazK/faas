from http import HTTPStatus
from typing import Any, cast
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.problem import Problem
from ...types import Response


def _get_kwargs(
    slug: str,
    user_id: str,
) -> dict[str, Any]:

    _kwargs: dict[str, Any] = {
        "method": "delete",
        "url": "/v1/orgs/{slug}/members/{user_id}".format(
            slug=quote(str(slug), safe=""),
            user_id=quote(str(user_id), safe=""),
        ),
    }

    return _kwargs


def _parse_response(*, client: AuthenticatedClient | Client, response: httpx.Response) -> Any | Problem | None:
    if response.status_code == 204:
        response_204 = cast(Any, None)
        return response_204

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

    if response.status_code == 503:
        response_503 = Problem.from_dict(response.json())

        return response_503

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(*, client: AuthenticatedClient | Client, response: httpx.Response) -> Response[Any | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    slug: str,
    user_id: str,
    *,
    client: AuthenticatedClient | Client,
) -> Response[Any | Problem]:
    """Remove a member.

     Owner-only (`org.remove_members`). Stamps `removed_at` on
    the row (the row stays for audit; live-cap count drops).
    Self-removal is rejected at the boundary. Removing an owner
    needs a signed-in browser session and step-up; removing the
    last owner surfaces as 409 `org_last_owner`. The member whose email
    the organization bills to cannot be removed while the organization
    has a billing customer (409 `billing_contact_member`); set another
    billing email with `PUT /v1/orgs/{slug}/billing/email` first.
    If the billing-contact check cannot complete, returns retryable 503
    without removing the member.

    Args:
        slug (str):
        user_id (str):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Any | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        user_id=user_id,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    user_id: str,
    *,
    client: AuthenticatedClient | Client,
) -> Any | Problem | None:
    """Remove a member.

     Owner-only (`org.remove_members`). Stamps `removed_at` on
    the row (the row stays for audit; live-cap count drops).
    Self-removal is rejected at the boundary. Removing an owner
    needs a signed-in browser session and step-up; removing the
    last owner surfaces as 409 `org_last_owner`. The member whose email
    the organization bills to cannot be removed while the organization
    has a billing customer (409 `billing_contact_member`); set another
    billing email with `PUT /v1/orgs/{slug}/billing/email` first.
    If the billing-contact check cannot complete, returns retryable 503
    without removing the member.

    Args:
        slug (str):
        user_id (str):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Any | Problem
    """

    return sync_detailed(
        slug=slug,
        user_id=user_id,
        client=client,
    ).parsed


async def asyncio_detailed(
    slug: str,
    user_id: str,
    *,
    client: AuthenticatedClient | Client,
) -> Response[Any | Problem]:
    """Remove a member.

     Owner-only (`org.remove_members`). Stamps `removed_at` on
    the row (the row stays for audit; live-cap count drops).
    Self-removal is rejected at the boundary. Removing an owner
    needs a signed-in browser session and step-up; removing the
    last owner surfaces as 409 `org_last_owner`. The member whose email
    the organization bills to cannot be removed while the organization
    has a billing customer (409 `billing_contact_member`); set another
    billing email with `PUT /v1/orgs/{slug}/billing/email` first.
    If the billing-contact check cannot complete, returns retryable 503
    without removing the member.

    Args:
        slug (str):
        user_id (str):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Any | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        user_id=user_id,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    user_id: str,
    *,
    client: AuthenticatedClient | Client,
) -> Any | Problem | None:
    """Remove a member.

     Owner-only (`org.remove_members`). Stamps `removed_at` on
    the row (the row stays for audit; live-cap count drops).
    Self-removal is rejected at the boundary. Removing an owner
    needs a signed-in browser session and step-up; removing the
    last owner surfaces as 409 `org_last_owner`. The member whose email
    the organization bills to cannot be removed while the organization
    has a billing customer (409 `billing_contact_member`); set another
    billing email with `PUT /v1/orgs/{slug}/billing/email` first.
    If the billing-contact check cannot complete, returns retryable 503
    without removing the member.

    Args:
        slug (str):
        user_id (str):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Any | Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            user_id=user_id,
            client=client,
        )
    ).parsed
