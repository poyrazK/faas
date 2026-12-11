from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.problem import Problem
from ...models.release_event_routing_impact import ReleaseEventRoutingImpact
from ...types import Response


def _get_kwargs(
    id: str,
    incident_id: UUID,
) -> dict[str, Any]:

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/deployments/{id}/event-routing-incidents/{incident_id}/impact".format(
            id=quote(str(id), safe=""),
            incident_id=quote(str(incident_id), safe=""),
        ),
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Problem | ReleaseEventRoutingImpact | None:
    if response.status_code == 200:
        response_200 = ReleaseEventRoutingImpact.from_dict(response.json())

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

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[Problem | ReleaseEventRoutingImpact]:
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
) -> Response[Problem | ReleaseEventRoutingImpact]:
    """Read the delivery impact of a release routing incident.

     Reads retained receipts published by the release's app and compares them with tested subscription
    declarations. Reports original delivery proof, receipt links, and coverage limits. Requires the same
    MFA and read scope as the event receipt API.

    Args:
        id (str):
        incident_id (UUID):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | ReleaseEventRoutingImpact]
    """

    kwargs = _get_kwargs(
        id=id,
        incident_id=incident_id,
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
) -> Problem | ReleaseEventRoutingImpact | None:
    """Read the delivery impact of a release routing incident.

     Reads retained receipts published by the release's app and compares them with tested subscription
    declarations. Reports original delivery proof, receipt links, and coverage limits. Requires the same
    MFA and read scope as the event receipt API.

    Args:
        id (str):
        incident_id (UUID):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | ReleaseEventRoutingImpact
    """

    return sync_detailed(
        id=id,
        incident_id=incident_id,
        client=client,
    ).parsed


async def asyncio_detailed(
    id: str,
    incident_id: UUID,
    *,
    client: AuthenticatedClient | Client,
) -> Response[Problem | ReleaseEventRoutingImpact]:
    """Read the delivery impact of a release routing incident.

     Reads retained receipts published by the release's app and compares them with tested subscription
    declarations. Reports original delivery proof, receipt links, and coverage limits. Requires the same
    MFA and read scope as the event receipt API.

    Args:
        id (str):
        incident_id (UUID):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | ReleaseEventRoutingImpact]
    """

    kwargs = _get_kwargs(
        id=id,
        incident_id=incident_id,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    id: str,
    incident_id: UUID,
    *,
    client: AuthenticatedClient | Client,
) -> Problem | ReleaseEventRoutingImpact | None:
    """Read the delivery impact of a release routing incident.

     Reads retained receipts published by the release's app and compares them with tested subscription
    declarations. Reports original delivery proof, receipt links, and coverage limits. Requires the same
    MFA and read scope as the event receipt API.

    Args:
        id (str):
        incident_id (UUID):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | ReleaseEventRoutingImpact
    """

    return (
        await asyncio_detailed(
            id=id,
            incident_id=incident_id,
            client=client,
        )
    ).parsed
