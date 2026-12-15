from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.event_replay_backfill_retry_response import EventReplayBackfillRetryResponse
from ...models.problem import Problem
from ...models.release_event_routing_recovery_retry_request import ReleaseEventRoutingRecoveryRetryRequest
from ...types import Response


def _get_kwargs(
    id: str,
    incident_id: UUID,
    *,
    body: ReleaseEventRoutingRecoveryRetryRequest,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/deployments/{id}/event-routing-incidents/{incident_id}/recovery/retry".format(
            id=quote(str(id), safe=""),
            incident_id=quote(str(incident_id), safe=""),
        ),
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> EventReplayBackfillRetryResponse | Problem | None:
    if response.status_code == 202:
        response_202 = EventReplayBackfillRetryResponse.from_dict(response.json())

        return response_202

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
) -> Response[EventReplayBackfillRetryResponse | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    id: str,
    incident_id: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: ReleaseEventRoutingRecoveryRetryRequest,
) -> Response[EventReplayBackfillRetryResponse | Problem]:
    """Retry routing for one approved recovery item.

     Requeues the observed failed attempt in its original backfill. With defer_on_capacity, Gregale saves
    eligible attempts that hit the active backfill limit for processing when capacity opens. Gregale
    rechecks the original acceptance, failed routing generation, and current tested route before
    requeuing. Requires deploy access to the publisher and tested subscriber.

    Args:
        id (str):
        incident_id (UUID):
        body (ReleaseEventRoutingRecoveryRetryRequest): Confirms a retry of eligible routing
            failures in the selected incident recovery job.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[EventReplayBackfillRetryResponse | Problem]
    """

    kwargs = _get_kwargs(
        id=id,
        incident_id=incident_id,
        body=body,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    id: str,
    incident_id: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: ReleaseEventRoutingRecoveryRetryRequest,
) -> EventReplayBackfillRetryResponse | Problem | None:
    """Retry routing for one approved recovery item.

     Requeues the observed failed attempt in its original backfill. With defer_on_capacity, Gregale saves
    eligible attempts that hit the active backfill limit for processing when capacity opens. Gregale
    rechecks the original acceptance, failed routing generation, and current tested route before
    requeuing. Requires deploy access to the publisher and tested subscriber.

    Args:
        id (str):
        incident_id (UUID):
        body (ReleaseEventRoutingRecoveryRetryRequest): Confirms a retry of eligible routing
            failures in the selected incident recovery job.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        EventReplayBackfillRetryResponse | Problem
    """

    return sync_detailed(
        id=id,
        incident_id=incident_id,
        client=client,
        body=body,
    ).parsed


async def asyncio_detailed(
    id: str,
    incident_id: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: ReleaseEventRoutingRecoveryRetryRequest,
) -> Response[EventReplayBackfillRetryResponse | Problem]:
    """Retry routing for one approved recovery item.

     Requeues the observed failed attempt in its original backfill. With defer_on_capacity, Gregale saves
    eligible attempts that hit the active backfill limit for processing when capacity opens. Gregale
    rechecks the original acceptance, failed routing generation, and current tested route before
    requeuing. Requires deploy access to the publisher and tested subscriber.

    Args:
        id (str):
        incident_id (UUID):
        body (ReleaseEventRoutingRecoveryRetryRequest): Confirms a retry of eligible routing
            failures in the selected incident recovery job.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[EventReplayBackfillRetryResponse | Problem]
    """

    kwargs = _get_kwargs(
        id=id,
        incident_id=incident_id,
        body=body,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    id: str,
    incident_id: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: ReleaseEventRoutingRecoveryRetryRequest,
) -> EventReplayBackfillRetryResponse | Problem | None:
    """Retry routing for one approved recovery item.

     Requeues the observed failed attempt in its original backfill. With defer_on_capacity, Gregale saves
    eligible attempts that hit the active backfill limit for processing when capacity opens. Gregale
    rechecks the original acceptance, failed routing generation, and current tested route before
    requeuing. Requires deploy access to the publisher and tested subscriber.

    Args:
        id (str):
        incident_id (UUID):
        body (ReleaseEventRoutingRecoveryRetryRequest): Confirms a retry of eligible routing
            failures in the selected incident recovery job.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        EventReplayBackfillRetryResponse | Problem
    """

    return (
        await asyncio_detailed(
            id=id,
            incident_id=incident_id,
            client=client,
            body=body,
        )
    ).parsed
