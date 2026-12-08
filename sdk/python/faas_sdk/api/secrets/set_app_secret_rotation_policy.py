from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.problem import Problem
from ...models.secret_rotation_policy import SecretRotationPolicy
from ...models.set_secret_rotation_policy_request import SetSecretRotationPolicyRequest
from ...types import UNSET, Response, Unset


def _get_kwargs(
    slug: str,
    key: str,
    *,
    body: SetSecretRotationPolicyRequest,
    scope: str | Unset = UNSET,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    params: dict[str, Any] = {}

    params["scope"] = scope

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "put",
        "url": "/v1/apps/{slug}/secrets/{key}/rotation".format(
            slug=quote(str(slug), safe=""),
            key=quote(str(key), safe=""),
        ),
        "params": params,
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Problem | SecretRotationPolicy | None:
    if response.status_code == 200:
        response_200 = SecretRotationPolicy.from_dict(response.json())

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
) -> Response[Problem | SecretRotationPolicy]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    slug: str,
    key: str,
    *,
    client: AuthenticatedClient | Client,
    body: SetSecretRotationPolicyRequest,
    scope: str | Unset = UNSET,
) -> Response[Problem | SecretRotationPolicy]:
    """Create or replace the rotation policy of one app key.

     The app route resolves an organization app through the app's own
    access check, so any member who may manage the app's secrets sets its
    policies without naming the organization. Only `every_days` is read
    from the body; the path and `scope` name the target.

    Args:
        slug (str):
        key (str):
        scope (str | Unset):
        body (SetSecretRotationPolicyRequest): One rotation policy target (see
            SecretRotationTarget) and its interval.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | SecretRotationPolicy]
    """

    kwargs = _get_kwargs(
        slug=slug,
        key=key,
        body=body,
        scope=scope,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    key: str,
    *,
    client: AuthenticatedClient | Client,
    body: SetSecretRotationPolicyRequest,
    scope: str | Unset = UNSET,
) -> Problem | SecretRotationPolicy | None:
    """Create or replace the rotation policy of one app key.

     The app route resolves an organization app through the app's own
    access check, so any member who may manage the app's secrets sets its
    policies without naming the organization. Only `every_days` is read
    from the body; the path and `scope` name the target.

    Args:
        slug (str):
        key (str):
        scope (str | Unset):
        body (SetSecretRotationPolicyRequest): One rotation policy target (see
            SecretRotationTarget) and its interval.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | SecretRotationPolicy
    """

    return sync_detailed(
        slug=slug,
        key=key,
        client=client,
        body=body,
        scope=scope,
    ).parsed


async def asyncio_detailed(
    slug: str,
    key: str,
    *,
    client: AuthenticatedClient | Client,
    body: SetSecretRotationPolicyRequest,
    scope: str | Unset = UNSET,
) -> Response[Problem | SecretRotationPolicy]:
    """Create or replace the rotation policy of one app key.

     The app route resolves an organization app through the app's own
    access check, so any member who may manage the app's secrets sets its
    policies without naming the organization. Only `every_days` is read
    from the body; the path and `scope` name the target.

    Args:
        slug (str):
        key (str):
        scope (str | Unset):
        body (SetSecretRotationPolicyRequest): One rotation policy target (see
            SecretRotationTarget) and its interval.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | SecretRotationPolicy]
    """

    kwargs = _get_kwargs(
        slug=slug,
        key=key,
        body=body,
        scope=scope,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    key: str,
    *,
    client: AuthenticatedClient | Client,
    body: SetSecretRotationPolicyRequest,
    scope: str | Unset = UNSET,
) -> Problem | SecretRotationPolicy | None:
    """Create or replace the rotation policy of one app key.

     The app route resolves an organization app through the app's own
    access check, so any member who may manage the app's secrets sets its
    policies without naming the organization. Only `every_days` is read
    from the body; the path and `scope` name the target.

    Args:
        slug (str):
        key (str):
        scope (str | Unset):
        body (SetSecretRotationPolicyRequest): One rotation policy target (see
            SecretRotationTarget) and its interval.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | SecretRotationPolicy
    """

    return (
        await asyncio_detailed(
            slug=slug,
            key=key,
            client=client,
            body=body,
            scope=scope,
        )
    ).parsed
