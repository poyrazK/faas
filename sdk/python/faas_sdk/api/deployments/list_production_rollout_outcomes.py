from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.list_production_rollout_outcomes_status import (
    ListProductionRolloutOutcomesStatus,
)
from ...models.problem import Problem
from ...models.production_rollout_history import ProductionRolloutHistory
from ...types import UNSET, Response, Unset


def _get_kwargs(
    slug: str,
    *,
    status: ListProductionRolloutOutcomesStatus | Unset = UNSET,
    attempt_id: str | Unset = UNSET,
    before: str | Unset = UNSET,
    limit: int | Unset = 20,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    json_status: str | Unset = UNSET
    if not isinstance(status, Unset):
        json_status = status

    params["status"] = json_status

    params["attempt_id"] = attempt_id

    params["before"] = before

    params["limit"] = limit

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/apps/{slug}/rollouts/history".format(
            slug=quote(str(slug), safe=""),
        ),
        "params": params,
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Problem | ProductionRolloutHistory | None:
    if response.status_code == 200:
        response_200 = ProductionRolloutHistory.from_dict(response.json())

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

    if response.status_code == 500:
        response_500 = Problem.from_dict(response.json())

        return response_500

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[Problem | ProductionRolloutHistory]:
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
    status: ListProductionRolloutOutcomesStatus | Unset = UNSET,
    attempt_id: str | Unset = UNSET,
    before: str | Unset = UNSET,
    limit: int | Unset = 20,
) -> Response[Problem | ProductionRolloutHistory]:
    """List retained production comparison rollout outcomes.

     Reads outcome evidence and any automatic investigation by promotion attempt. Reports current
    production traffic separately.

    Args:
        slug (str):
        status (ListProductionRolloutOutcomesStatus | Unset):
        attempt_id (str | Unset):
        before (str | Unset):
        limit (int | Unset):  Default: 20.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | ProductionRolloutHistory]
    """

    kwargs = _get_kwargs(
        slug=slug,
        status=status,
        attempt_id=attempt_id,
        before=before,
        limit=limit,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    status: ListProductionRolloutOutcomesStatus | Unset = UNSET,
    attempt_id: str | Unset = UNSET,
    before: str | Unset = UNSET,
    limit: int | Unset = 20,
) -> Problem | ProductionRolloutHistory | None:
    """List retained production comparison rollout outcomes.

     Reads outcome evidence and any automatic investigation by promotion attempt. Reports current
    production traffic separately.

    Args:
        slug (str):
        status (ListProductionRolloutOutcomesStatus | Unset):
        attempt_id (str | Unset):
        before (str | Unset):
        limit (int | Unset):  Default: 20.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | ProductionRolloutHistory
    """

    return sync_detailed(
        slug=slug,
        client=client,
        status=status,
        attempt_id=attempt_id,
        before=before,
        limit=limit,
    ).parsed


async def asyncio_detailed(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    status: ListProductionRolloutOutcomesStatus | Unset = UNSET,
    attempt_id: str | Unset = UNSET,
    before: str | Unset = UNSET,
    limit: int | Unset = 20,
) -> Response[Problem | ProductionRolloutHistory]:
    """List retained production comparison rollout outcomes.

     Reads outcome evidence and any automatic investigation by promotion attempt. Reports current
    production traffic separately.

    Args:
        slug (str):
        status (ListProductionRolloutOutcomesStatus | Unset):
        attempt_id (str | Unset):
        before (str | Unset):
        limit (int | Unset):  Default: 20.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | ProductionRolloutHistory]
    """

    kwargs = _get_kwargs(
        slug=slug,
        status=status,
        attempt_id=attempt_id,
        before=before,
        limit=limit,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    status: ListProductionRolloutOutcomesStatus | Unset = UNSET,
    attempt_id: str | Unset = UNSET,
    before: str | Unset = UNSET,
    limit: int | Unset = 20,
) -> Problem | ProductionRolloutHistory | None:
    """List retained production comparison rollout outcomes.

     Reads outcome evidence and any automatic investigation by promotion attempt. Reports current
    production traffic separately.

    Args:
        slug (str):
        status (ListProductionRolloutOutcomesStatus | Unset):
        attempt_id (str | Unset):
        before (str | Unset):
        limit (int | Unset):  Default: 20.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | ProductionRolloutHistory
    """

    return (
        await asyncio_detailed(
            slug=slug,
            client=client,
            status=status,
            attempt_id=attempt_id,
            before=before,
            limit=limit,
        )
    ).parsed
