from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.canary_impact_response import CanaryImpactResponse
from ...models.problem import Problem
from ...types import UNSET, Response, Unset


def _get_kwargs(
    slug: str,
    deployment: UUID,
    *,
    budget_ms: int | Unset = 500,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    params["budget_ms"] = budget_ms

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/apps/{slug}/route-health/deployments/{deployment}/impact".format(
            slug=quote(str(slug), safe=""),
            deployment=quote(str(deployment), safe=""),
        ),
        "params": params,
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> CanaryImpactResponse | Problem | None:
    if response.status_code == 200:
        response_200 = CanaryImpactResponse.from_dict(response.json())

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
) -> Response[CanaryImpactResponse | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    slug: str,
    deployment: UUID,
    *,
    client: AuthenticatedClient | Client,
    budget_ms: int | Unset = 500,
) -> Response[CanaryImpactResponse | Problem]:
    """Compare the active canary and stable latency budget impact.

     Compares up to 30 settled whole minutes in the active production
    canary step. Uses retained production requests that participated in
    rollout routing. For each exact route and method, matches minutes
    with traffic on both deployments and applies each stable minute's
    breach rate to its canary traffic. May return bounded estimates when
    a retained bucket spans the requested budget. Routes are ordered by
    the lower bound of estimated excess breaches. This read is advisory.

    Args:
        slug (str):
        deployment (UUID):
        budget_ms (int | Unset):  Default: 500.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[CanaryImpactResponse | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        deployment=deployment,
        budget_ms=budget_ms,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    deployment: UUID,
    *,
    client: AuthenticatedClient | Client,
    budget_ms: int | Unset = 500,
) -> CanaryImpactResponse | Problem | None:
    """Compare the active canary and stable latency budget impact.

     Compares up to 30 settled whole minutes in the active production
    canary step. Uses retained production requests that participated in
    rollout routing. For each exact route and method, matches minutes
    with traffic on both deployments and applies each stable minute's
    breach rate to its canary traffic. May return bounded estimates when
    a retained bucket spans the requested budget. Routes are ordered by
    the lower bound of estimated excess breaches. This read is advisory.

    Args:
        slug (str):
        deployment (UUID):
        budget_ms (int | Unset):  Default: 500.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        CanaryImpactResponse | Problem
    """

    return sync_detailed(
        slug=slug,
        deployment=deployment,
        client=client,
        budget_ms=budget_ms,
    ).parsed


async def asyncio_detailed(
    slug: str,
    deployment: UUID,
    *,
    client: AuthenticatedClient | Client,
    budget_ms: int | Unset = 500,
) -> Response[CanaryImpactResponse | Problem]:
    """Compare the active canary and stable latency budget impact.

     Compares up to 30 settled whole minutes in the active production
    canary step. Uses retained production requests that participated in
    rollout routing. For each exact route and method, matches minutes
    with traffic on both deployments and applies each stable minute's
    breach rate to its canary traffic. May return bounded estimates when
    a retained bucket spans the requested budget. Routes are ordered by
    the lower bound of estimated excess breaches. This read is advisory.

    Args:
        slug (str):
        deployment (UUID):
        budget_ms (int | Unset):  Default: 500.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[CanaryImpactResponse | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        deployment=deployment,
        budget_ms=budget_ms,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    deployment: UUID,
    *,
    client: AuthenticatedClient | Client,
    budget_ms: int | Unset = 500,
) -> CanaryImpactResponse | Problem | None:
    """Compare the active canary and stable latency budget impact.

     Compares up to 30 settled whole minutes in the active production
    canary step. Uses retained production requests that participated in
    rollout routing. For each exact route and method, matches minutes
    with traffic on both deployments and applies each stable minute's
    breach rate to its canary traffic. May return bounded estimates when
    a retained bucket spans the requested budget. Routes are ordered by
    the lower bound of estimated excess breaches. This read is advisory.

    Args:
        slug (str):
        deployment (UUID):
        budget_ms (int | Unset):  Default: 500.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        CanaryImpactResponse | Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            deployment=deployment,
            client=client,
            budget_ms=budget_ms,
        )
    ).parsed
