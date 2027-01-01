from http import HTTPStatus
from typing import Any

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.problem import Problem
from ...models.sandbox_desktop_one_call_run_request import SandboxDesktopOneCallRunRequest
from ...models.sandbox_desktop_run import SandboxDesktopRun
from ...types import UNSET, Response, Unset


def _get_kwargs(
    *,
    body: SandboxDesktopOneCallRunRequest,
    idempotency_key: str | Unset = UNSET,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}
    if not isinstance(idempotency_key, Unset):
        headers["Idempotency-Key"] = idempotency_key

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/desktop-runs",
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Problem | SandboxDesktopRun | None:
    if response.status_code == 202:
        response_202 = SandboxDesktopRun.from_dict(response.json())

        return response_202

    if response.status_code == 400:
        response_400 = Problem.from_dict(response.json())

        return response_400

    if response.status_code == 401:
        response_401 = Problem.from_dict(response.json())

        return response_401

    if response.status_code == 402:
        response_402 = Problem.from_dict(response.json())

        return response_402

    if response.status_code == 403:
        response_403 = Problem.from_dict(response.json())

        return response_403

    if response.status_code == 404:
        response_404 = Problem.from_dict(response.json())

        return response_404

    if response.status_code == 409:
        response_409 = Problem.from_dict(response.json())

        return response_409

    if response.status_code == 422:
        response_422 = Problem.from_dict(response.json())

        return response_422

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
) -> Response[Problem | SandboxDesktopRun]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    *,
    client: AuthenticatedClient | Client,
    body: SandboxDesktopOneCallRunRequest,
    idempotency_key: str | Unset = UNSET,
) -> Response[Problem | SandboxDesktopRun]:
    """Open a desktop session and give it a goal.

     The desktop session closes when the run ends.

    Args:
        idempotency_key (str | Unset):
        body (SandboxDesktopOneCallRunRequest): A goal and the desktop session to open for the
            run.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | SandboxDesktopRun]
    """

    kwargs = _get_kwargs(
        body=body,
        idempotency_key=idempotency_key,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    *,
    client: AuthenticatedClient | Client,
    body: SandboxDesktopOneCallRunRequest,
    idempotency_key: str | Unset = UNSET,
) -> Problem | SandboxDesktopRun | None:
    """Open a desktop session and give it a goal.

     The desktop session closes when the run ends.

    Args:
        idempotency_key (str | Unset):
        body (SandboxDesktopOneCallRunRequest): A goal and the desktop session to open for the
            run.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | SandboxDesktopRun
    """

    return sync_detailed(
        client=client,
        body=body,
        idempotency_key=idempotency_key,
    ).parsed


async def asyncio_detailed(
    *,
    client: AuthenticatedClient | Client,
    body: SandboxDesktopOneCallRunRequest,
    idempotency_key: str | Unset = UNSET,
) -> Response[Problem | SandboxDesktopRun]:
    """Open a desktop session and give it a goal.

     The desktop session closes when the run ends.

    Args:
        idempotency_key (str | Unset):
        body (SandboxDesktopOneCallRunRequest): A goal and the desktop session to open for the
            run.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | SandboxDesktopRun]
    """

    kwargs = _get_kwargs(
        body=body,
        idempotency_key=idempotency_key,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    *,
    client: AuthenticatedClient | Client,
    body: SandboxDesktopOneCallRunRequest,
    idempotency_key: str | Unset = UNSET,
) -> Problem | SandboxDesktopRun | None:
    """Open a desktop session and give it a goal.

     The desktop session closes when the run ends.

    Args:
        idempotency_key (str | Unset):
        body (SandboxDesktopOneCallRunRequest): A goal and the desktop session to open for the
            run.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | SandboxDesktopRun
    """

    return (
        await asyncio_detailed(
            client=client,
            body=body,
            idempotency_key=idempotency_key,
        )
    ).parsed
