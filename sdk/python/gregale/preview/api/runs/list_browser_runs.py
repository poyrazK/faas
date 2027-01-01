from http import HTTPStatus
from typing import Any

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.list_browser_runs_state import ListBrowserRunsState
from ...models.problem import Problem
from ...models.sandbox_run_list import SandboxRunList
from ...types import UNSET, Response, Unset


def _get_kwargs(
    *,
    state: ListBrowserRunsState | Unset = UNSET,
    before: str | Unset = UNSET,
    limit: int | Unset = 50,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    json_state: str | Unset = UNSET
    if not isinstance(state, Unset):
        json_state = state

    params["state"] = json_state

    params["before"] = before

    params["limit"] = limit

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/browser-runs",
        "params": params,
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Problem | SandboxRunList | None:
    if response.status_code == 200:
        response_200 = SandboxRunList.from_dict(response.json())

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
) -> Response[Problem | SandboxRunList]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    *,
    client: AuthenticatedClient | Client,
    state: ListBrowserRunsState | Unset = UNSET,
    before: str | Unset = UNSET,
    limit: int | Unset = 50,
) -> Response[Problem | SandboxRunList]:
    """List browser runs from every sandbox session, newest first.

     Requires access to browser runs.

    Args:
        state (ListBrowserRunsState | Unset):
        before (str | Unset):
        limit (int | Unset):  Default: 50.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | SandboxRunList]
    """

    kwargs = _get_kwargs(
        state=state,
        before=before,
        limit=limit,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    *,
    client: AuthenticatedClient | Client,
    state: ListBrowserRunsState | Unset = UNSET,
    before: str | Unset = UNSET,
    limit: int | Unset = 50,
) -> Problem | SandboxRunList | None:
    """List browser runs from every sandbox session, newest first.

     Requires access to browser runs.

    Args:
        state (ListBrowserRunsState | Unset):
        before (str | Unset):
        limit (int | Unset):  Default: 50.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | SandboxRunList
    """

    return sync_detailed(
        client=client,
        state=state,
        before=before,
        limit=limit,
    ).parsed


async def asyncio_detailed(
    *,
    client: AuthenticatedClient | Client,
    state: ListBrowserRunsState | Unset = UNSET,
    before: str | Unset = UNSET,
    limit: int | Unset = 50,
) -> Response[Problem | SandboxRunList]:
    """List browser runs from every sandbox session, newest first.

     Requires access to browser runs.

    Args:
        state (ListBrowserRunsState | Unset):
        before (str | Unset):
        limit (int | Unset):  Default: 50.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | SandboxRunList]
    """

    kwargs = _get_kwargs(
        state=state,
        before=before,
        limit=limit,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    *,
    client: AuthenticatedClient | Client,
    state: ListBrowserRunsState | Unset = UNSET,
    before: str | Unset = UNSET,
    limit: int | Unset = 50,
) -> Problem | SandboxRunList | None:
    """List browser runs from every sandbox session, newest first.

     Requires access to browser runs.

    Args:
        state (ListBrowserRunsState | Unset):
        before (str | Unset):
        limit (int | Unset):  Default: 50.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | SandboxRunList
    """

    return (
        await asyncio_detailed(
            client=client,
            state=state,
            before=before,
            limit=limit,
        )
    ).parsed
