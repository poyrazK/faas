from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.problem import Problem
from ...models.production_replay_repair import ProductionReplayRepair
from ...types import UNSET, Response, Unset


def _get_kwargs(
    slug: str,
    comparison: UUID,
    *,
    include_fixture: bool | Unset = UNSET,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    params["include_fixture"] = include_fixture

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/apps/{slug}/replay-comparisons/{comparison}/repair".format(
            slug=quote(str(slug), safe=""),
            comparison=quote(str(comparison), safe=""),
        ),
        "params": params,
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Problem | ProductionReplayRepair | None:
    if response.status_code == 200:
        response_200 = ProductionReplayRepair.from_dict(response.json())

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

    if response.status_code == 503:
        response_503 = Problem.from_dict(response.json())

        return response_503

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[Problem | ProductionReplayRepair]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    slug: str,
    comparison: UUID,
    *,
    client: AuthenticatedClient | Client,
    include_fixture: bool | Unset = UNSET,
) -> Response[Problem | ProductionReplayRepair]:
    """Resolve an isolated replay comparison to the candidate's exact repair source.

     Returns a source handoff for an isolated replay with a passing baseline and a failing candidate. The
    handoff supports local GET repair.

    Args:
        slug (str):
        comparison (UUID):
        include_fixture (bool | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | ProductionReplayRepair]
    """

    kwargs = _get_kwargs(
        slug=slug,
        comparison=comparison,
        include_fixture=include_fixture,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    comparison: UUID,
    *,
    client: AuthenticatedClient | Client,
    include_fixture: bool | Unset = UNSET,
) -> Problem | ProductionReplayRepair | None:
    """Resolve an isolated replay comparison to the candidate's exact repair source.

     Returns a source handoff for an isolated replay with a passing baseline and a failing candidate. The
    handoff supports local GET repair.

    Args:
        slug (str):
        comparison (UUID):
        include_fixture (bool | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | ProductionReplayRepair
    """

    return sync_detailed(
        slug=slug,
        comparison=comparison,
        client=client,
        include_fixture=include_fixture,
    ).parsed


async def asyncio_detailed(
    slug: str,
    comparison: UUID,
    *,
    client: AuthenticatedClient | Client,
    include_fixture: bool | Unset = UNSET,
) -> Response[Problem | ProductionReplayRepair]:
    """Resolve an isolated replay comparison to the candidate's exact repair source.

     Returns a source handoff for an isolated replay with a passing baseline and a failing candidate. The
    handoff supports local GET repair.

    Args:
        slug (str):
        comparison (UUID):
        include_fixture (bool | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | ProductionReplayRepair]
    """

    kwargs = _get_kwargs(
        slug=slug,
        comparison=comparison,
        include_fixture=include_fixture,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    comparison: UUID,
    *,
    client: AuthenticatedClient | Client,
    include_fixture: bool | Unset = UNSET,
) -> Problem | ProductionReplayRepair | None:
    """Resolve an isolated replay comparison to the candidate's exact repair source.

     Returns a source handoff for an isolated replay with a passing baseline and a failing candidate. The
    handoff supports local GET repair.

    Args:
        slug (str):
        comparison (UUID):
        include_fixture (bool | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | ProductionReplayRepair
    """

    return (
        await asyncio_detailed(
            slug=slug,
            comparison=comparison,
            client=client,
            include_fixture=include_fixture,
        )
    ).parsed
