from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.problem import Problem
from ...models.secret_rotation_report_response import SecretRotationReportResponse
from ...types import UNSET, Response, Unset


def _get_kwargs(
    slug: str,
    *,
    scope: str | Unset = UNSET,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    params["scope"] = scope

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/apps/{slug}/secrets/rotation".format(
            slug=quote(str(slug), safe=""),
        ),
        "params": params,
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Problem | SecretRotationReportResponse | None:
    if response.status_code == 200:
        response_200 = SecretRotationReportResponse.from_dict(response.json())

        return response_200

    if response.status_code == 401:
        response_401 = Problem.from_dict(response.json())

        return response_401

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
) -> Response[Problem | SecretRotationReportResponse]:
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
    scope: str | Unset = UNSET,
) -> Response[Problem | SecretRotationReportResponse]:
    """Report the keys with a rotation policy that an app reads.

     The keys with a policy that the app reads in a deployment scope: its
    own secrets, values of secret groups linked to it or to its project
    environment, and that environment's secrets. `gregale deploy` warns
    with it; nothing is blocked.

    Args:
        slug (str):
        scope (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | SecretRotationReportResponse]
    """

    kwargs = _get_kwargs(
        slug=slug,
        scope=scope,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    scope: str | Unset = UNSET,
) -> Problem | SecretRotationReportResponse | None:
    """Report the keys with a rotation policy that an app reads.

     The keys with a policy that the app reads in a deployment scope: its
    own secrets, values of secret groups linked to it or to its project
    environment, and that environment's secrets. `gregale deploy` warns
    with it; nothing is blocked.

    Args:
        slug (str):
        scope (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | SecretRotationReportResponse
    """

    return sync_detailed(
        slug=slug,
        client=client,
        scope=scope,
    ).parsed


async def asyncio_detailed(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    scope: str | Unset = UNSET,
) -> Response[Problem | SecretRotationReportResponse]:
    """Report the keys with a rotation policy that an app reads.

     The keys with a policy that the app reads in a deployment scope: its
    own secrets, values of secret groups linked to it or to its project
    environment, and that environment's secrets. `gregale deploy` warns
    with it; nothing is blocked.

    Args:
        slug (str):
        scope (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | SecretRotationReportResponse]
    """

    kwargs = _get_kwargs(
        slug=slug,
        scope=scope,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    scope: str | Unset = UNSET,
) -> Problem | SecretRotationReportResponse | None:
    """Report the keys with a rotation policy that an app reads.

     The keys with a policy that the app reads in a deployment scope: its
    own secrets, values of secret groups linked to it or to its project
    environment, and that environment's secrets. `gregale deploy` warns
    with it; nothing is blocked.

    Args:
        slug (str):
        scope (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | SecretRotationReportResponse
    """

    return (
        await asyncio_detailed(
            slug=slug,
            client=client,
            scope=scope,
        )
    ).parsed
