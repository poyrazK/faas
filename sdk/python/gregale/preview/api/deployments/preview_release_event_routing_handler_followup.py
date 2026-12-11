from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.problem import Problem
from ...models.release_event_routing_handler_followup_preview import ReleaseEventRoutingHandlerFollowupPreview
from ...types import Response


def _get_kwargs(
    id: str,
    incident_id: UUID,
    batch_id: UUID,
    selection_id: UUID,
) -> dict[str, Any]:

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/deployments/{id}/event-routing-incidents/{incident_id}/recovery/retry-batches/{batch_id}/retry-handlers/{selection_id}/follow-up".format(
            id=quote(str(id), safe=""),
            incident_id=quote(str(incident_id), safe=""),
            batch_id=quote(str(batch_id), safe=""),
            selection_id=quote(str(selection_id), safe=""),
        ),
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Problem | ReleaseEventRoutingHandlerFollowupPreview | None:
    if response.status_code == 200:
        response_200 = ReleaseEventRoutingHandlerFollowupPreview.from_dict(response.json())

        return response_200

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

    if response.status_code == 503:
        response_503 = Problem.from_dict(response.json())

        return response_503

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[Problem | ReleaseEventRoutingHandlerFollowupPreview]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    id: str,
    incident_id: UUID,
    batch_id: UUID,
    selection_id: UUID,
    *,
    client: AuthenticatedClient | Client,
) -> Response[Problem | ReleaseEventRoutingHandlerFollowupPreview]:
    """Preview follow-up retries from a saved handler selection.

     Shows the serving subscriber release, eligible failed or dead-lettered replays, and a reason for
    each ineligible item. Requires read access to the publisher and subscriber.

    Args:
        id (str):
        incident_id (UUID):
        batch_id (UUID):
        selection_id (UUID):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | ReleaseEventRoutingHandlerFollowupPreview]
    """

    kwargs = _get_kwargs(
        id=id,
        incident_id=incident_id,
        batch_id=batch_id,
        selection_id=selection_id,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    id: str,
    incident_id: UUID,
    batch_id: UUID,
    selection_id: UUID,
    *,
    client: AuthenticatedClient | Client,
) -> Problem | ReleaseEventRoutingHandlerFollowupPreview | None:
    """Preview follow-up retries from a saved handler selection.

     Shows the serving subscriber release, eligible failed or dead-lettered replays, and a reason for
    each ineligible item. Requires read access to the publisher and subscriber.

    Args:
        id (str):
        incident_id (UUID):
        batch_id (UUID):
        selection_id (UUID):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | ReleaseEventRoutingHandlerFollowupPreview
    """

    return sync_detailed(
        id=id,
        incident_id=incident_id,
        batch_id=batch_id,
        selection_id=selection_id,
        client=client,
    ).parsed


async def asyncio_detailed(
    id: str,
    incident_id: UUID,
    batch_id: UUID,
    selection_id: UUID,
    *,
    client: AuthenticatedClient | Client,
) -> Response[Problem | ReleaseEventRoutingHandlerFollowupPreview]:
    """Preview follow-up retries from a saved handler selection.

     Shows the serving subscriber release, eligible failed or dead-lettered replays, and a reason for
    each ineligible item. Requires read access to the publisher and subscriber.

    Args:
        id (str):
        incident_id (UUID):
        batch_id (UUID):
        selection_id (UUID):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | ReleaseEventRoutingHandlerFollowupPreview]
    """

    kwargs = _get_kwargs(
        id=id,
        incident_id=incident_id,
        batch_id=batch_id,
        selection_id=selection_id,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    id: str,
    incident_id: UUID,
    batch_id: UUID,
    selection_id: UUID,
    *,
    client: AuthenticatedClient | Client,
) -> Problem | ReleaseEventRoutingHandlerFollowupPreview | None:
    """Preview follow-up retries from a saved handler selection.

     Shows the serving subscriber release, eligible failed or dead-lettered replays, and a reason for
    each ineligible item. Requires read access to the publisher and subscriber.

    Args:
        id (str):
        incident_id (UUID):
        batch_id (UUID):
        selection_id (UUID):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | ReleaseEventRoutingHandlerFollowupPreview
    """

    return (
        await asyncio_detailed(
            id=id,
            incident_id=incident_id,
            batch_id=batch_id,
            selection_id=selection_id,
            client=client,
        )
    ).parsed
