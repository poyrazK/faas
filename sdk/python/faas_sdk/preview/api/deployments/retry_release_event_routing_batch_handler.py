from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.problem import Problem
from ...models.release_event_routing_retry_batch import ReleaseEventRoutingRetryBatch
from ...models.release_event_routing_retry_batch_handler_request import ReleaseEventRoutingRetryBatchHandlerRequest
from ...types import Response


def _get_kwargs(
    id: str,
    incident_id: UUID,
    batch_id: UUID,
    *,
    body: ReleaseEventRoutingRetryBatchHandlerRequest,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/deployments/{id}/event-routing-incidents/{incident_id}/recovery/retry-batches/{batch_id}/retry-handler".format(
            id=quote(str(id), safe=""),
            incident_id=quote(str(incident_id), safe=""),
            batch_id=quote(str(batch_id), safe=""),
        ),
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Problem | ReleaseEventRoutingRetryBatch | None:
    if response.status_code == 202:
        response_202 = ReleaseEventRoutingRetryBatch.from_dict(response.json())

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
) -> Response[Problem | ReleaseEventRoutingRetryBatch]:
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
    *,
    client: AuthenticatedClient | Client,
    body: ReleaseEventRoutingRetryBatchHandlerRequest,
) -> Response[Problem | ReleaseEventRoutingRetryBatch]:
    """Replay the failed subscriber invocation for one routing retry batch item.

     Submit the handler_retry object from the batch result. Gregale verifies the retained receipt and the
    exact failed or dead-lettered invocation generation. Concurrent requests reuse the same execution
    replay. Requires deploy access to the publisher and tested subscriber.

    Args:
        id (str):
        incident_id (UUID):
        batch_id (UUID):
        body (ReleaseEventRoutingRetryBatchHandlerRequest): Identifies the confirmed batch item
            whose terminal handler should be replayed.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | ReleaseEventRoutingRetryBatch]
    """

    kwargs = _get_kwargs(
        id=id,
        incident_id=incident_id,
        batch_id=batch_id,
        body=body,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    id: str,
    incident_id: UUID,
    batch_id: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: ReleaseEventRoutingRetryBatchHandlerRequest,
) -> Problem | ReleaseEventRoutingRetryBatch | None:
    """Replay the failed subscriber invocation for one routing retry batch item.

     Submit the handler_retry object from the batch result. Gregale verifies the retained receipt and the
    exact failed or dead-lettered invocation generation. Concurrent requests reuse the same execution
    replay. Requires deploy access to the publisher and tested subscriber.

    Args:
        id (str):
        incident_id (UUID):
        batch_id (UUID):
        body (ReleaseEventRoutingRetryBatchHandlerRequest): Identifies the confirmed batch item
            whose terminal handler should be replayed.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | ReleaseEventRoutingRetryBatch
    """

    return sync_detailed(
        id=id,
        incident_id=incident_id,
        batch_id=batch_id,
        client=client,
        body=body,
    ).parsed


async def asyncio_detailed(
    id: str,
    incident_id: UUID,
    batch_id: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: ReleaseEventRoutingRetryBatchHandlerRequest,
) -> Response[Problem | ReleaseEventRoutingRetryBatch]:
    """Replay the failed subscriber invocation for one routing retry batch item.

     Submit the handler_retry object from the batch result. Gregale verifies the retained receipt and the
    exact failed or dead-lettered invocation generation. Concurrent requests reuse the same execution
    replay. Requires deploy access to the publisher and tested subscriber.

    Args:
        id (str):
        incident_id (UUID):
        batch_id (UUID):
        body (ReleaseEventRoutingRetryBatchHandlerRequest): Identifies the confirmed batch item
            whose terminal handler should be replayed.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | ReleaseEventRoutingRetryBatch]
    """

    kwargs = _get_kwargs(
        id=id,
        incident_id=incident_id,
        batch_id=batch_id,
        body=body,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    id: str,
    incident_id: UUID,
    batch_id: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: ReleaseEventRoutingRetryBatchHandlerRequest,
) -> Problem | ReleaseEventRoutingRetryBatch | None:
    """Replay the failed subscriber invocation for one routing retry batch item.

     Submit the handler_retry object from the batch result. Gregale verifies the retained receipt and the
    exact failed or dead-lettered invocation generation. Concurrent requests reuse the same execution
    replay. Requires deploy access to the publisher and tested subscriber.

    Args:
        id (str):
        incident_id (UUID):
        batch_id (UUID):
        body (ReleaseEventRoutingRetryBatchHandlerRequest): Identifies the confirmed batch item
            whose terminal handler should be replayed.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | ReleaseEventRoutingRetryBatch
    """

    return (
        await asyncio_detailed(
            id=id,
            incident_id=incident_id,
            batch_id=batch_id,
            client=client,
            body=body,
        )
    ).parsed
