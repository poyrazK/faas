from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.problem import Problem
from ...models.secret_rotation_policy import SecretRotationPolicy
from ...models.set_secret_rotation_policy_request import SetSecretRotationPolicyRequest
from ...types import Response


def _get_kwargs(
    organization: str,
    *,
    body: SetSecretRotationPolicyRequest,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "put",
        "url": "/v1/orgs/{organization}/secret-rotation-policies".format(
            organization=quote(str(organization), safe=""),
        ),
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
) -> Response[Problem | SecretRotationPolicy]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    organization: str,
    *,
    client: AuthenticatedClient | Client,
    body: SetSecretRotationPolicyRequest,
) -> Response[Problem | SecretRotationPolicy]:
    """Create or replace an organization secret rotation policy.

     Same as the personal PUT, for a target the organization owns.

    Args:
        organization (str):
        body (SetSecretRotationPolicyRequest): One rotation policy target (see
            SecretRotationTarget) and its interval.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | SecretRotationPolicy]
    """

    kwargs = _get_kwargs(
        organization=organization,
        body=body,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    organization: str,
    *,
    client: AuthenticatedClient | Client,
    body: SetSecretRotationPolicyRequest,
) -> Problem | SecretRotationPolicy | None:
    """Create or replace an organization secret rotation policy.

     Same as the personal PUT, for a target the organization owns.

    Args:
        organization (str):
        body (SetSecretRotationPolicyRequest): One rotation policy target (see
            SecretRotationTarget) and its interval.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | SecretRotationPolicy
    """

    return sync_detailed(
        organization=organization,
        client=client,
        body=body,
    ).parsed


async def asyncio_detailed(
    organization: str,
    *,
    client: AuthenticatedClient | Client,
    body: SetSecretRotationPolicyRequest,
) -> Response[Problem | SecretRotationPolicy]:
    """Create or replace an organization secret rotation policy.

     Same as the personal PUT, for a target the organization owns.

    Args:
        organization (str):
        body (SetSecretRotationPolicyRequest): One rotation policy target (see
            SecretRotationTarget) and its interval.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | SecretRotationPolicy]
    """

    kwargs = _get_kwargs(
        organization=organization,
        body=body,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    organization: str,
    *,
    client: AuthenticatedClient | Client,
    body: SetSecretRotationPolicyRequest,
) -> Problem | SecretRotationPolicy | None:
    """Create or replace an organization secret rotation policy.

     Same as the personal PUT, for a target the organization owns.

    Args:
        organization (str):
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
            organization=organization,
            client=client,
            body=body,
        )
    ).parsed
