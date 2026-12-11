from http import HTTPStatus
from typing import Any, cast
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.problem import Problem
from ...models.stream_deployment_logs_follow import StreamDeploymentLogsFollow
from ...types import UNSET, Response, Unset


def _get_kwargs(
    id: str,
    *,
    before_seq: int | Unset = UNSET,
    limit: int | Unset = UNSET,
    follow: StreamDeploymentLogsFollow | Unset = 0,
    build_id: UUID | Unset = UNSET,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    params["before_seq"] = before_seq

    params["limit"] = limit

    json_follow: int | Unset = UNSET
    if not isinstance(follow, Unset):
        json_follow = follow

    params["follow"] = json_follow

    json_build_id: str | Unset = UNSET
    if not isinstance(build_id, Unset):
        json_build_id = str(build_id)
    params["build_id"] = json_build_id

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/deployments/{id}/logs".format(
            id=quote(str(id), safe=""),
        ),
        "params": params,
    }

    return _kwargs


def _parse_response(*, client: AuthenticatedClient | Client, response: httpx.Response) -> Any | Problem | None:
    if response.status_code == 200:
        response_200 = cast(Any, None)
        return response_200

    if response.status_code == 400:
        response_400 = Problem.from_dict(response.json())

        return response_400

    if response.status_code == 401:
        response_401 = Problem.from_dict(response.json())

        return response_401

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


def _build_response(*, client: AuthenticatedClient | Client, response: httpx.Response) -> Response[Any | Problem]:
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
    before_seq: int | Unset = UNSET,
    limit: int | Unset = UNSET,
    follow: StreamDeploymentLogsFollow | Unset = 0,
    build_id: UUID | Unset = UNSET,
) -> Response[Any | Problem]:
    r"""Stream build logs (SSE).

     Server-Sent Events stream of build logs. `follow=1` holds the
    connection open until the build completes.

    the stream also publishes one `event: stage` frame
    per named pipeline stage the customer's deploy passes
    through. The frame shape is:

        event: stage
        data: {\"name\":\"<StageName>\",\"started_at\":\"<RFC3339Nano>\",\"duration_ms\":<int64>,\"statu
    s\":\"in_progress\"|\"completed\"|\"failed\"[,\"reason\":\"<string>\"]}

    `name` is one of the closed 6-stage vocabulary:
    `source_download`, `dependency_restore`, `image_build`,
    `security_scan`, `snapshot_prepare`, `readiness`. The CLI
    renders the stream as a live ticker on a TTY (ANSI cursor-up
    redraw) with a static one-line-per-frame fallback when
    stdout is not a TTY / `--json` is set / `NO_COLOR` is
    non-empty. Customers wiring their own consumer should treat
    the frame as additive — the existing `event: log` /
    `event: status` / `event: end` shapes are unchanged.

    Args:
        id (str):
        before_seq (int | Unset):
        limit (int | Unset):
        follow (StreamDeploymentLogsFollow | Unset):  Default: 0.
        build_id (UUID | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Any | Problem]
    """

    kwargs = _get_kwargs(
        id=id,
        before_seq=before_seq,
        limit=limit,
        follow=follow,
        build_id=build_id,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    id: str,
    *,
    client: AuthenticatedClient | Client,
    before_seq: int | Unset = UNSET,
    limit: int | Unset = UNSET,
    follow: StreamDeploymentLogsFollow | Unset = 0,
    build_id: UUID | Unset = UNSET,
) -> Any | Problem | None:
    r"""Stream build logs (SSE).

     Server-Sent Events stream of build logs. `follow=1` holds the
    connection open until the build completes.

    the stream also publishes one `event: stage` frame
    per named pipeline stage the customer's deploy passes
    through. The frame shape is:

        event: stage
        data: {\"name\":\"<StageName>\",\"started_at\":\"<RFC3339Nano>\",\"duration_ms\":<int64>,\"statu
    s\":\"in_progress\"|\"completed\"|\"failed\"[,\"reason\":\"<string>\"]}

    `name` is one of the closed 6-stage vocabulary:
    `source_download`, `dependency_restore`, `image_build`,
    `security_scan`, `snapshot_prepare`, `readiness`. The CLI
    renders the stream as a live ticker on a TTY (ANSI cursor-up
    redraw) with a static one-line-per-frame fallback when
    stdout is not a TTY / `--json` is set / `NO_COLOR` is
    non-empty. Customers wiring their own consumer should treat
    the frame as additive — the existing `event: log` /
    `event: status` / `event: end` shapes are unchanged.

    Args:
        id (str):
        before_seq (int | Unset):
        limit (int | Unset):
        follow (StreamDeploymentLogsFollow | Unset):  Default: 0.
        build_id (UUID | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Any | Problem
    """

    return sync_detailed(
        id=id,
        client=client,
        before_seq=before_seq,
        limit=limit,
        follow=follow,
        build_id=build_id,
    ).parsed


async def asyncio_detailed(
    id: str,
    *,
    client: AuthenticatedClient | Client,
    before_seq: int | Unset = UNSET,
    limit: int | Unset = UNSET,
    follow: StreamDeploymentLogsFollow | Unset = 0,
    build_id: UUID | Unset = UNSET,
) -> Response[Any | Problem]:
    r"""Stream build logs (SSE).

     Server-Sent Events stream of build logs. `follow=1` holds the
    connection open until the build completes.

    the stream also publishes one `event: stage` frame
    per named pipeline stage the customer's deploy passes
    through. The frame shape is:

        event: stage
        data: {\"name\":\"<StageName>\",\"started_at\":\"<RFC3339Nano>\",\"duration_ms\":<int64>,\"statu
    s\":\"in_progress\"|\"completed\"|\"failed\"[,\"reason\":\"<string>\"]}

    `name` is one of the closed 6-stage vocabulary:
    `source_download`, `dependency_restore`, `image_build`,
    `security_scan`, `snapshot_prepare`, `readiness`. The CLI
    renders the stream as a live ticker on a TTY (ANSI cursor-up
    redraw) with a static one-line-per-frame fallback when
    stdout is not a TTY / `--json` is set / `NO_COLOR` is
    non-empty. Customers wiring their own consumer should treat
    the frame as additive — the existing `event: log` /
    `event: status` / `event: end` shapes are unchanged.

    Args:
        id (str):
        before_seq (int | Unset):
        limit (int | Unset):
        follow (StreamDeploymentLogsFollow | Unset):  Default: 0.
        build_id (UUID | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Any | Problem]
    """

    kwargs = _get_kwargs(
        id=id,
        before_seq=before_seq,
        limit=limit,
        follow=follow,
        build_id=build_id,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    id: str,
    *,
    client: AuthenticatedClient | Client,
    before_seq: int | Unset = UNSET,
    limit: int | Unset = UNSET,
    follow: StreamDeploymentLogsFollow | Unset = 0,
    build_id: UUID | Unset = UNSET,
) -> Any | Problem | None:
    r"""Stream build logs (SSE).

     Server-Sent Events stream of build logs. `follow=1` holds the
    connection open until the build completes.

    the stream also publishes one `event: stage` frame
    per named pipeline stage the customer's deploy passes
    through. The frame shape is:

        event: stage
        data: {\"name\":\"<StageName>\",\"started_at\":\"<RFC3339Nano>\",\"duration_ms\":<int64>,\"statu
    s\":\"in_progress\"|\"completed\"|\"failed\"[,\"reason\":\"<string>\"]}

    `name` is one of the closed 6-stage vocabulary:
    `source_download`, `dependency_restore`, `image_build`,
    `security_scan`, `snapshot_prepare`, `readiness`. The CLI
    renders the stream as a live ticker on a TTY (ANSI cursor-up
    redraw) with a static one-line-per-frame fallback when
    stdout is not a TTY / `--json` is set / `NO_COLOR` is
    non-empty. Customers wiring their own consumer should treat
    the frame as additive — the existing `event: log` /
    `event: status` / `event: end` shapes are unchanged.

    Args:
        id (str):
        before_seq (int | Unset):
        limit (int | Unset):
        follow (StreamDeploymentLogsFollow | Unset):  Default: 0.
        build_id (UUID | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Any | Problem
    """

    return (
        await asyncio_detailed(
            id=id,
            client=client,
            before_seq=before_seq,
            limit=limit,
            follow=follow,
            build_id=build_id,
        )
    ).parsed
