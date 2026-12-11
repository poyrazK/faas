from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.problem import Problem
from ...models.release_efficiency_response import ReleaseEfficiencyResponse
from ...types import Response


def _get_kwargs(
    slug: str,
    id: UUID,
) -> dict[str, Any]:

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/apps/{slug}/deployments/{id}/efficiency".format(
            slug=quote(str(slug), safe=""),
            id=quote(str(id), safe=""),
        ),
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Problem | ReleaseEfficiencyResponse | None:
    if response.status_code == 200:
        response_200 = ReleaseEfficiencyResponse.from_dict(response.json())

        return response_200

    if response.status_code == 400:
        response_400 = Problem.from_dict(response.json())

        return response_400

    if response.status_code == 401:
        response_401 = Problem.from_dict(response.json())

        return response_401

    if response.status_code == 402:
        response_402 = Problem.from_dict(response.json())

        return response_402

    if response.status_code == 403:
        response_403 = Problem.from_dict(response.json())

        return response_403

    if response.status_code == 404:
        response_404 = Problem.from_dict(response.json())

        return response_404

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


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[Problem | ReleaseEfficiencyResponse]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    slug: str,
    id: UUID,
    *,
    client: AuthenticatedClient | Client,
) -> Response[Problem | ReleaseEfficiencyResponse]:
    """Compare measured compute and request outcomes around a production rollout.

     Compares a settled 15-minute window before the rollout started with
    a 15-minute window after the release took full production traffic.
    Requires observed traffic from one release per window, similar HTTP
    traffic and complete request and metering coverage. The comparison
    is advisory and returns an explicit status when evidence is unavailable.

    Args:
        slug (str):
        id (UUID):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | ReleaseEfficiencyResponse]
    """

    kwargs = _get_kwargs(
        slug=slug,
        id=id,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    id: UUID,
    *,
    client: AuthenticatedClient | Client,
) -> Problem | ReleaseEfficiencyResponse | None:
    """Compare measured compute and request outcomes around a production rollout.

     Compares a settled 15-minute window before the rollout started with
    a 15-minute window after the release took full production traffic.
    Requires observed traffic from one release per window, similar HTTP
    traffic and complete request and metering coverage. The comparison
    is advisory and returns an explicit status when evidence is unavailable.

    Args:
        slug (str):
        id (UUID):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | ReleaseEfficiencyResponse
    """

    return sync_detailed(
        slug=slug,
        id=id,
        client=client,
    ).parsed


async def asyncio_detailed(
    slug: str,
    id: UUID,
    *,
    client: AuthenticatedClient | Client,
) -> Response[Problem | ReleaseEfficiencyResponse]:
    """Compare measured compute and request outcomes around a production rollout.

     Compares a settled 15-minute window before the rollout started with
    a 15-minute window after the release took full production traffic.
    Requires observed traffic from one release per window, similar HTTP
    traffic and complete request and metering coverage. The comparison
    is advisory and returns an explicit status when evidence is unavailable.

    Args:
        slug (str):
        id (UUID):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | ReleaseEfficiencyResponse]
    """

    kwargs = _get_kwargs(
        slug=slug,
        id=id,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    id: UUID,
    *,
    client: AuthenticatedClient | Client,
) -> Problem | ReleaseEfficiencyResponse | None:
    """Compare measured compute and request outcomes around a production rollout.

     Compares a settled 15-minute window before the rollout started with
    a 15-minute window after the release took full production traffic.
    Requires observed traffic from one release per window, similar HTTP
    traffic and complete request and metering coverage. The comparison
    is advisory and returns an explicit status when evidence is unavailable.

    Args:
        slug (str):
        id (UUID):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | ReleaseEfficiencyResponse
    """

    return (
        await asyncio_detailed(
            slug=slug,
            id=id,
            client=client,
        )
    ).parsed
