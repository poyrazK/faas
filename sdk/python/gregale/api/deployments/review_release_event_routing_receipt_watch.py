from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.problem import Problem
from ...models.release_event_routing_receipt_evidence import ReleaseEventRoutingReceiptEvidence
from ...types import Response


def _get_kwargs(
    id: str,
    incident_id: UUID,
    watch_id: UUID,
) -> dict[str, Any]:

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/deployments/{id}/event-routing-incidents/{incident_id}/recovery/receipt-watches/{watch_id}/review".format(
            id=quote(str(id), safe=""),
            incident_id=quote(str(incident_id), safe=""),
            watch_id=quote(str(watch_id), safe=""),
        ),
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Problem | ReleaseEventRoutingReceiptEvidence | None:
    if response.status_code == 200:
        response_200 = ReleaseEventRoutingReceiptEvidence.from_dict(response.json())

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
) -> Response[Problem | ReleaseEventRoutingReceiptEvidence]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    id: str,
    incident_id: UUID,
    watch_id: UUID,
    *,
    client: AuthenticatedClient | Client,
) -> Response[Problem | ReleaseEventRoutingReceiptEvidence]:
    """Recheck the exact receipt from an eligible routing watch.

     Reads current evidence using the original receipt identity stored by the watch. An approved backfill
    returns its exact item and available handler evidence. An eligible receipt awaiting approval returns
    a one-receipt selection. Requires read access to the publisher and tested subscriber apps.

    Args:
        id (str):
        incident_id (UUID):
        watch_id (UUID):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | ReleaseEventRoutingReceiptEvidence]
    """

    kwargs = _get_kwargs(
        id=id,
        incident_id=incident_id,
        watch_id=watch_id,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    id: str,
    incident_id: UUID,
    watch_id: UUID,
    *,
    client: AuthenticatedClient | Client,
) -> Problem | ReleaseEventRoutingReceiptEvidence | None:
    """Recheck the exact receipt from an eligible routing watch.

     Reads current evidence using the original receipt identity stored by the watch. An approved backfill
    returns its exact item and available handler evidence. An eligible receipt awaiting approval returns
    a one-receipt selection. Requires read access to the publisher and tested subscriber apps.

    Args:
        id (str):
        incident_id (UUID):
        watch_id (UUID):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | ReleaseEventRoutingReceiptEvidence
    """

    return sync_detailed(
        id=id,
        incident_id=incident_id,
        watch_id=watch_id,
        client=client,
    ).parsed


async def asyncio_detailed(
    id: str,
    incident_id: UUID,
    watch_id: UUID,
    *,
    client: AuthenticatedClient | Client,
) -> Response[Problem | ReleaseEventRoutingReceiptEvidence]:
    """Recheck the exact receipt from an eligible routing watch.

     Reads current evidence using the original receipt identity stored by the watch. An approved backfill
    returns its exact item and available handler evidence. An eligible receipt awaiting approval returns
    a one-receipt selection. Requires read access to the publisher and tested subscriber apps.

    Args:
        id (str):
        incident_id (UUID):
        watch_id (UUID):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | ReleaseEventRoutingReceiptEvidence]
    """

    kwargs = _get_kwargs(
        id=id,
        incident_id=incident_id,
        watch_id=watch_id,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    id: str,
    incident_id: UUID,
    watch_id: UUID,
    *,
    client: AuthenticatedClient | Client,
) -> Problem | ReleaseEventRoutingReceiptEvidence | None:
    """Recheck the exact receipt from an eligible routing watch.

     Reads current evidence using the original receipt identity stored by the watch. An approved backfill
    returns its exact item and available handler evidence. An eligible receipt awaiting approval returns
    a one-receipt selection. Requires read access to the publisher and tested subscriber apps.

    Args:
        id (str):
        incident_id (UUID):
        watch_id (UUID):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | ReleaseEventRoutingReceiptEvidence
    """

    return (
        await asyncio_detailed(
            id=id,
            incident_id=incident_id,
            watch_id=watch_id,
            client=client,
        )
    ).parsed
