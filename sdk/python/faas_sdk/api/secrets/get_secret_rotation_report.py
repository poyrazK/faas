from http import HTTPStatus
from typing import Any

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.get_secret_rotation_report_status import (
    GetSecretRotationReportStatus,
)
from ...models.problem import Problem
from ...models.secret_rotation_report_response import SecretRotationReportResponse
from ...types import UNSET, Response, Unset


def _get_kwargs(
    *,
    status: GetSecretRotationReportStatus | Unset = UNSET,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    json_status: str | Unset = UNSET
    if not isinstance(status, Unset):
        json_status = status

    params["status"] = json_status

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/secrets/rotation",
        "params": params,
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Problem | SecretRotationReportResponse | None:
    if response.status_code == 200:
        response_200 = SecretRotationReportResponse.from_dict(response.json())

        return response_200

    if response.status_code == 400:
        response_400 = Problem.from_dict(response.json())

        return response_400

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
) -> Response[Problem | SecretRotationReportResponse]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    *,
    client: AuthenticatedClient | Client,
    status: GetSecretRotationReportStatus | Unset = UNSET,
) -> Response[Problem | SecretRotationReportResponse]:
    """Report your own keys that have a rotation policy.

     Every sealed key covered by a rotation policy (its own or the owner
    default): app secrets, secret-group values and project environment
    secrets, with when the value last changed, when it is due and whether
    it is ok, due soon or overdue. Most overdue first. Never a value.

    Args:
        status (GetSecretRotationReportStatus | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | SecretRotationReportResponse]
    """

    kwargs = _get_kwargs(
        status=status,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    *,
    client: AuthenticatedClient | Client,
    status: GetSecretRotationReportStatus | Unset = UNSET,
) -> Problem | SecretRotationReportResponse | None:
    """Report your own keys that have a rotation policy.

     Every sealed key covered by a rotation policy (its own or the owner
    default): app secrets, secret-group values and project environment
    secrets, with when the value last changed, when it is due and whether
    it is ok, due soon or overdue. Most overdue first. Never a value.

    Args:
        status (GetSecretRotationReportStatus | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | SecretRotationReportResponse
    """

    return sync_detailed(
        client=client,
        status=status,
    ).parsed


async def asyncio_detailed(
    *,
    client: AuthenticatedClient | Client,
    status: GetSecretRotationReportStatus | Unset = UNSET,
) -> Response[Problem | SecretRotationReportResponse]:
    """Report your own keys that have a rotation policy.

     Every sealed key covered by a rotation policy (its own or the owner
    default): app secrets, secret-group values and project environment
    secrets, with when the value last changed, when it is due and whether
    it is ok, due soon or overdue. Most overdue first. Never a value.

    Args:
        status (GetSecretRotationReportStatus | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | SecretRotationReportResponse]
    """

    kwargs = _get_kwargs(
        status=status,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    *,
    client: AuthenticatedClient | Client,
    status: GetSecretRotationReportStatus | Unset = UNSET,
) -> Problem | SecretRotationReportResponse | None:
    """Report your own keys that have a rotation policy.

     Every sealed key covered by a rotation policy (its own or the owner
    default): app secrets, secret-group values and project environment
    secrets, with when the value last changed, when it is due and whether
    it is ok, due soon or overdue. Most overdue first. Never a value.

    Args:
        status (GetSecretRotationReportStatus | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | SecretRotationReportResponse
    """

    return (
        await asyncio_detailed(
            client=client,
            status=status,
        )
    ).parsed
