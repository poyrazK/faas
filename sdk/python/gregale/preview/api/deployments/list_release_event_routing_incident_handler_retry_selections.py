from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.list_release_event_routing_incident_handler_retry_selections_filter import (
    ListReleaseEventRoutingIncidentHandlerRetrySelectionsFilter,
)
from ...models.problem import Problem
from ...models.release_event_routing_handler_retry_selection_page import ReleaseEventRoutingHandlerRetrySelectionPage
from ...types import UNSET, Response, Unset


def _get_kwargs(
    id: str,
    incident_id: UUID,
    *,
    filter_: ListReleaseEventRoutingIncidentHandlerRetrySelectionsFilter | Unset = UNSET,
    after: UUID | Unset = UNSET,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    json_filter_: str | Unset = UNSET
    if not isinstance(filter_, Unset):
        json_filter_ = filter_

    params["filter"] = json_filter_

    json_after: str | Unset = UNSET
    if not isinstance(after, Unset):
        json_after = str(after)
    params["after"] = json_after

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/deployments/{id}/event-routing-incidents/{incident_id}/recovery/retry-handlers".format(
            id=quote(str(id), safe=""),
            incident_id=quote(str(incident_id), safe=""),
        ),
        "params": params,
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Problem | ReleaseEventRoutingHandlerRetrySelectionPage | None:
    if response.status_code == 200:
        response_200 = ReleaseEventRoutingHandlerRetrySelectionPage.from_dict(response.json())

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

    if response.status_code == 503:
        response_503 = Problem.from_dict(response.json())

        return response_503

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[Problem | ReleaseEventRoutingHandlerRetrySelectionPage]:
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
    filter_: ListReleaseEventRoutingIncidentHandlerRetrySelectionsFilter | Unset = UNSET,
    after: UUID | Unset = UNSET,
) -> Response[Problem | ReleaseEventRoutingHandlerRetrySelectionPage]:
    """List handler retry selections across a routing incident.

     Returns up to 20 selections per page, newest first, with each selection's batch_id. Requires read
    access to the publisher and tested subscriber. A filtered page may contain no matches and still have
    a next_cursor for older selections.

    Args:
        id (str):
        incident_id (UUID):
        filter_ (ListReleaseEventRoutingIncidentHandlerRetrySelectionsFilter | Unset):
        after (UUID | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | ReleaseEventRoutingHandlerRetrySelectionPage]
    """

    kwargs = _get_kwargs(
        id=id,
        incident_id=incident_id,
        filter_=filter_,
        after=after,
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
    filter_: ListReleaseEventRoutingIncidentHandlerRetrySelectionsFilter | Unset = UNSET,
    after: UUID | Unset = UNSET,
) -> Problem | ReleaseEventRoutingHandlerRetrySelectionPage | None:
    """List handler retry selections across a routing incident.

     Returns up to 20 selections per page, newest first, with each selection's batch_id. Requires read
    access to the publisher and tested subscriber. A filtered page may contain no matches and still have
    a next_cursor for older selections.

    Args:
        id (str):
        incident_id (UUID):
        filter_ (ListReleaseEventRoutingIncidentHandlerRetrySelectionsFilter | Unset):
        after (UUID | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | ReleaseEventRoutingHandlerRetrySelectionPage
    """

    return sync_detailed(
        id=id,
        incident_id=incident_id,
        client=client,
        filter_=filter_,
        after=after,
    ).parsed


async def asyncio_detailed(
    id: str,
    incident_id: UUID,
    *,
    client: AuthenticatedClient | Client,
    filter_: ListReleaseEventRoutingIncidentHandlerRetrySelectionsFilter | Unset = UNSET,
    after: UUID | Unset = UNSET,
) -> Response[Problem | ReleaseEventRoutingHandlerRetrySelectionPage]:
    """List handler retry selections across a routing incident.

     Returns up to 20 selections per page, newest first, with each selection's batch_id. Requires read
    access to the publisher and tested subscriber. A filtered page may contain no matches and still have
    a next_cursor for older selections.

    Args:
        id (str):
        incident_id (UUID):
        filter_ (ListReleaseEventRoutingIncidentHandlerRetrySelectionsFilter | Unset):
        after (UUID | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | ReleaseEventRoutingHandlerRetrySelectionPage]
    """

    kwargs = _get_kwargs(
        id=id,
        incident_id=incident_id,
        filter_=filter_,
        after=after,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    id: str,
    incident_id: UUID,
    *,
    client: AuthenticatedClient | Client,
    filter_: ListReleaseEventRoutingIncidentHandlerRetrySelectionsFilter | Unset = UNSET,
    after: UUID | Unset = UNSET,
) -> Problem | ReleaseEventRoutingHandlerRetrySelectionPage | None:
    """List handler retry selections across a routing incident.

     Returns up to 20 selections per page, newest first, with each selection's batch_id. Requires read
    access to the publisher and tested subscriber. A filtered page may contain no matches and still have
    a next_cursor for older selections.

    Args:
        id (str):
        incident_id (UUID):
        filter_ (ListReleaseEventRoutingIncidentHandlerRetrySelectionsFilter | Unset):
        after (UUID | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | ReleaseEventRoutingHandlerRetrySelectionPage
    """

    return (
        await asyncio_detailed(
            id=id,
            incident_id=incident_id,
            client=client,
            filter_=filter_,
            after=after,
        )
    ).parsed
