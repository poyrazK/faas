from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.apply_release_event_execution_recovery_body import ApplyReleaseEventExecutionRecoveryBody
from ...models.event_recovery_job import EventRecoveryJob
from ...models.problem import Problem
from ...types import Response


def _get_kwargs(
    id: str,
    *,
    body: ApplyReleaseEventExecutionRecoveryBody,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/deployments/{id}/event-recovery/executions".format(
            id=quote(str(id), safe=""),
        ),
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> EventRecoveryJob | Problem | None:
    if response.status_code == 202:
        response_202 = EventRecoveryJob.from_dict(response.json())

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
) -> Response[EventRecoveryJob | Problem]:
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
    body: ApplyReleaseEventExecutionRecoveryBody,
) -> Response[EventRecoveryJob | Problem]:
    """Approve replay of selected confirmed terminal handler failures.

     Creates a durable execution recovery job after rechecking proof and the restored release. Repeated
    approval of the same selection returns the same retained job.

    Args:
        id (str):
        body (ApplyReleaseEventExecutionRecoveryBody):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[EventRecoveryJob | Problem]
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
    body: ApplyReleaseEventExecutionRecoveryBody,
) -> EventRecoveryJob | Problem | None:
    """Approve replay of selected confirmed terminal handler failures.

     Creates a durable execution recovery job after rechecking proof and the restored release. Repeated
    approval of the same selection returns the same retained job.

    Args:
        id (str):
        body (ApplyReleaseEventExecutionRecoveryBody):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        EventRecoveryJob | Problem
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
    body: ApplyReleaseEventExecutionRecoveryBody,
) -> Response[EventRecoveryJob | Problem]:
    """Approve replay of selected confirmed terminal handler failures.

     Creates a durable execution recovery job after rechecking proof and the restored release. Repeated
    approval of the same selection returns the same retained job.

    Args:
        id (str):
        body (ApplyReleaseEventExecutionRecoveryBody):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[EventRecoveryJob | Problem]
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
    body: ApplyReleaseEventExecutionRecoveryBody,
) -> EventRecoveryJob | Problem | None:
    """Approve replay of selected confirmed terminal handler failures.

     Creates a durable execution recovery job after rechecking proof and the restored release. Repeated
    approval of the same selection returns the same retained job.

    Args:
        id (str):
        body (ApplyReleaseEventExecutionRecoveryBody):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        EventRecoveryJob | Problem
    """

    return (
        await asyncio_detailed(
            id=id,
            client=client,
            body=body,
        )
    ).parsed
