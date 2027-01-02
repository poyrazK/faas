from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.get_sandbox_session_run_state import GetSandboxSessionRunState
from ...models.get_sandbox_session_run_steps import GetSandboxSessionRunSteps
from ...models.problem import Problem
from ...models.sandbox_desktop_run import SandboxDesktopRun
from ...types import UNSET, Response, Unset


def _get_kwargs(
    id: UUID,
    run_id: UUID,
    *,
    steps: GetSandboxSessionRunSteps | Unset = UNSET,
    wait: int | Unset = UNSET,
    state: GetSandboxSessionRunState | Unset = UNSET,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    json_steps: str | Unset = UNSET
    if not isinstance(steps, Unset):
        json_steps = steps

    params["steps"] = json_steps

    params["wait"] = wait

    json_state: str | Unset = UNSET
    if not isinstance(state, Unset):
        json_state = state

    params["state"] = json_state

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/sandboxes/{id}/runs/{run_id}".format(
            id=quote(str(id), safe=""),
            run_id=quote(str(run_id), safe=""),
        ),
        "params": params,
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Problem | SandboxDesktopRun | None:
    if response.status_code == 200:
        response_200 = SandboxDesktopRun.from_dict(response.json())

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

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[Problem | SandboxDesktopRun]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    id: UUID,
    run_id: UUID,
    *,
    client: AuthenticatedClient | Client,
    steps: GetSandboxSessionRunSteps | Unset = UNSET,
    wait: int | Unset = UNSET,
    state: GetSandboxSessionRunState | Unset = UNSET,
) -> Response[Problem | SandboxDesktopRun]:
    """Read a model-driven run.

    Args:
        id (UUID):
        run_id (UUID):
        steps (GetSandboxSessionRunSteps | Unset):
        wait (int | Unset):
        state (GetSandboxSessionRunState | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | SandboxDesktopRun]
    """

    kwargs = _get_kwargs(
        id=id,
        run_id=run_id,
        steps=steps,
        wait=wait,
        state=state,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    id: UUID,
    run_id: UUID,
    *,
    client: AuthenticatedClient | Client,
    steps: GetSandboxSessionRunSteps | Unset = UNSET,
    wait: int | Unset = UNSET,
    state: GetSandboxSessionRunState | Unset = UNSET,
) -> Problem | SandboxDesktopRun | None:
    """Read a model-driven run.

    Args:
        id (UUID):
        run_id (UUID):
        steps (GetSandboxSessionRunSteps | Unset):
        wait (int | Unset):
        state (GetSandboxSessionRunState | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | SandboxDesktopRun
    """

    return sync_detailed(
        id=id,
        run_id=run_id,
        client=client,
        steps=steps,
        wait=wait,
        state=state,
    ).parsed


async def asyncio_detailed(
    id: UUID,
    run_id: UUID,
    *,
    client: AuthenticatedClient | Client,
    steps: GetSandboxSessionRunSteps | Unset = UNSET,
    wait: int | Unset = UNSET,
    state: GetSandboxSessionRunState | Unset = UNSET,
) -> Response[Problem | SandboxDesktopRun]:
    """Read a model-driven run.

    Args:
        id (UUID):
        run_id (UUID):
        steps (GetSandboxSessionRunSteps | Unset):
        wait (int | Unset):
        state (GetSandboxSessionRunState | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | SandboxDesktopRun]
    """

    kwargs = _get_kwargs(
        id=id,
        run_id=run_id,
        steps=steps,
        wait=wait,
        state=state,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    id: UUID,
    run_id: UUID,
    *,
    client: AuthenticatedClient | Client,
    steps: GetSandboxSessionRunSteps | Unset = UNSET,
    wait: int | Unset = UNSET,
    state: GetSandboxSessionRunState | Unset = UNSET,
) -> Problem | SandboxDesktopRun | None:
    """Read a model-driven run.

    Args:
        id (UUID):
        run_id (UUID):
        steps (GetSandboxSessionRunSteps | Unset):
        wait (int | Unset):
        state (GetSandboxSessionRunState | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | SandboxDesktopRun
    """

    return (
        await asyncio_detailed(
            id=id,
            run_id=run_id,
            client=client,
            steps=steps,
            wait=wait,
            state=state,
        )
    ).parsed
