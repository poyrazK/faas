from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.event_replay_backfill_job_response import EventReplayBackfillJobResponse
from ...models.problem import Problem
from ...models.release_event_recovery_request import ReleaseEventRecoveryRequest
from ...types import Response


def _get_kwargs(
    id: str,
    *,
    body: ReleaseEventRecoveryRequest,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/deployments/{id}/event-recovery".format(
            id=quote(str(id), safe=""),
        ),
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> EventReplayBackfillJobResponse | Problem | None:
    if response.status_code == 202:
        response_202 = EventReplayBackfillJobResponse.from_dict(response.json())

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

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[EventReplayBackfillJobResponse | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    id: str,
    *,
    client: AuthenticatedClient | Client,
    body: ReleaseEventRecoveryRequest,
) -> Response[EventReplayBackfillJobResponse | Problem]:
    """Approve a selected set of receipts for release recovery.

     Creates an ordinary event backfill for the approved receipts after rechecking the rollback,
    subscription, existing deliveries and age limits.

    Args:
        id (str):
        body (ReleaseEventRecoveryRequest): Confirms the exact receipts in a release recovery
            selection.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[EventReplayBackfillJobResponse | Problem]
    """

    kwargs = _get_kwargs(
        id=id,
        body=body,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    id: str,
    *,
    client: AuthenticatedClient | Client,
    body: ReleaseEventRecoveryRequest,
) -> EventReplayBackfillJobResponse | Problem | None:
    """Approve a selected set of receipts for release recovery.

     Creates an ordinary event backfill for the approved receipts after rechecking the rollback,
    subscription, existing deliveries and age limits.

    Args:
        id (str):
        body (ReleaseEventRecoveryRequest): Confirms the exact receipts in a release recovery
            selection.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        EventReplayBackfillJobResponse | Problem
    """

    return sync_detailed(
        id=id,
        client=client,
        body=body,
    ).parsed


async def asyncio_detailed(
    id: str,
    *,
    client: AuthenticatedClient | Client,
    body: ReleaseEventRecoveryRequest,
) -> Response[EventReplayBackfillJobResponse | Problem]:
    """Approve a selected set of receipts for release recovery.

     Creates an ordinary event backfill for the approved receipts after rechecking the rollback,
    subscription, existing deliveries and age limits.

    Args:
        id (str):
        body (ReleaseEventRecoveryRequest): Confirms the exact receipts in a release recovery
            selection.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[EventReplayBackfillJobResponse | Problem]
    """

    kwargs = _get_kwargs(
        id=id,
        body=body,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    id: str,
    *,
    client: AuthenticatedClient | Client,
    body: ReleaseEventRecoveryRequest,
) -> EventReplayBackfillJobResponse | Problem | None:
    """Approve a selected set of receipts for release recovery.

     Creates an ordinary event backfill for the approved receipts after rechecking the rollback,
    subscription, existing deliveries and age limits.

    Args:
        id (str):
        body (ReleaseEventRecoveryRequest): Confirms the exact receipts in a release recovery
            selection.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        EventReplayBackfillJobResponse | Problem
    """

    return (
        await asyncio_detailed(
            id=id,
            client=client,
            body=body,
        )
    ).parsed
