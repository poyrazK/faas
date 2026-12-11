from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.job_prefix_task_objects_response import JobPrefixTaskObjectsResponse
from ...models.problem import Problem
from ...types import Response


def _get_kwargs(
    run: UUID,
    index: int,
) -> dict[str, Any]:

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/runtime/job-runs/{run}/tasks/{index}/objects".format(
            run=quote(str(run), safe=""),
            index=quote(str(index), safe=""),
        ),
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> JobPrefixTaskObjectsResponse | Problem | None:
    if response.status_code == 200:
        response_200 = JobPrefixTaskObjectsResponse.from_dict(response.json())

        return response_200

    if response.status_code == 403:
        response_403 = Problem.from_dict(response.json())

        return response_403

    if response.status_code == 429:
        response_429 = Problem.from_dict(response.json())

        return response_429

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[JobPrefixTaskObjectsResponse | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    run: UUID,
    index: int,
    *,
    client: AuthenticatedClient,
) -> Response[JobPrefixTaskObjectsResponse | Problem]:
    """List a prefix run task's objects.

     The objects assigned to this task, in key order, presigned when the run set presign (preview job-
    object-prefix-runs, ADR-20261211103408). Only the task's live attempt may call it, with the
    capability the scheduler injected; it answers no-store.

    Args:
        run (UUID):
        index (int):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[JobPrefixTaskObjectsResponse | Problem]
    """

    kwargs = _get_kwargs(
        run=run,
        index=index,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    run: UUID,
    index: int,
    *,
    client: AuthenticatedClient,
) -> JobPrefixTaskObjectsResponse | Problem | None:
    """List a prefix run task's objects.

     The objects assigned to this task, in key order, presigned when the run set presign (preview job-
    object-prefix-runs, ADR-20261211103408). Only the task's live attempt may call it, with the
    capability the scheduler injected; it answers no-store.

    Args:
        run (UUID):
        index (int):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        JobPrefixTaskObjectsResponse | Problem
    """

    return sync_detailed(
        run=run,
        index=index,
        client=client,
    ).parsed


async def asyncio_detailed(
    run: UUID,
    index: int,
    *,
    client: AuthenticatedClient,
) -> Response[JobPrefixTaskObjectsResponse | Problem]:
    """List a prefix run task's objects.

     The objects assigned to this task, in key order, presigned when the run set presign (preview job-
    object-prefix-runs, ADR-20261211103408). Only the task's live attempt may call it, with the
    capability the scheduler injected; it answers no-store.

    Args:
        run (UUID):
        index (int):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[JobPrefixTaskObjectsResponse | Problem]
    """

    kwargs = _get_kwargs(
        run=run,
        index=index,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    run: UUID,
    index: int,
    *,
    client: AuthenticatedClient,
) -> JobPrefixTaskObjectsResponse | Problem | None:
    """List a prefix run task's objects.

     The objects assigned to this task, in key order, presigned when the run set presign (preview job-
    object-prefix-runs, ADR-20261211103408). Only the task's live attempt may call it, with the
    capability the scheduler injected; it answers no-store.

    Args:
        run (UUID):
        index (int):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        JobPrefixTaskObjectsResponse | Problem
    """

    return (
        await asyncio_detailed(
            run=run,
            index=index,
            client=client,
        )
    ).parsed
