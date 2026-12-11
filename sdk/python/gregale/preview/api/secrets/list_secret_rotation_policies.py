from http import HTTPStatus
from typing import Any

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.problem import Problem
from ...models.secret_rotation_policies_response import SecretRotationPoliciesResponse
from ...types import Response


def _get_kwargs() -> dict[str, Any]:

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/secret-rotation-policies",
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Problem | SecretRotationPoliciesResponse | None:
    if response.status_code == 200:
        response_200 = SecretRotationPoliciesResponse.from_dict(response.json())

        return response_200

    if response.status_code == 401:
        response_401 = Problem.from_dict(response.json())

        return response_401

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
) -> Response[Problem | SecretRotationPoliciesResponse]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    *,
    client: AuthenticatedClient | Client,
) -> Response[Problem | SecretRotationPoliciesResponse]:
    """List your own secret rotation policies.

     Rotation policies say how often a sealed key should get a new value: one
    key of an app scope, of a secret group or of a project environment, plus
    an owner default for every key without its own policy. Policies only
    report overdue keys; they never rotate or block anything.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | SecretRotationPoliciesResponse]
    """

    kwargs = _get_kwargs()

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    *,
    client: AuthenticatedClient | Client,
) -> Problem | SecretRotationPoliciesResponse | None:
    """List your own secret rotation policies.

     Rotation policies say how often a sealed key should get a new value: one
    key of an app scope, of a secret group or of a project environment, plus
    an owner default for every key without its own policy. Policies only
    report overdue keys; they never rotate or block anything.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | SecretRotationPoliciesResponse
    """

    return sync_detailed(
        client=client,
    ).parsed


async def asyncio_detailed(
    *,
    client: AuthenticatedClient | Client,
) -> Response[Problem | SecretRotationPoliciesResponse]:
    """List your own secret rotation policies.

     Rotation policies say how often a sealed key should get a new value: one
    key of an app scope, of a secret group or of a project environment, plus
    an owner default for every key without its own policy. Policies only
    report overdue keys; they never rotate or block anything.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | SecretRotationPoliciesResponse]
    """

    kwargs = _get_kwargs()

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    *,
    client: AuthenticatedClient | Client,
) -> Problem | SecretRotationPoliciesResponse | None:
    """List your own secret rotation policies.

     Rotation policies say how often a sealed key should get a new value: one
    key of an app scope, of a secret group or of a project environment, plus
    an owner default for every key without its own policy. Policies only
    report overdue keys; they never rotate or block anything.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | SecretRotationPoliciesResponse
    """

    return (
        await asyncio_detailed(
            client=client,
        )
    ).parsed
