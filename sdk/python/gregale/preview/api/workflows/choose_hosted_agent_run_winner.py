from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.choose_hosted_agent_run_winner_request import ChooseHostedAgentRunWinnerRequest
from ...models.hosted_agent_run import HostedAgentRun
from ...models.problem import Problem
from ...types import Response


def _get_kwargs(
    id: UUID,
    *,
    body: ChooseHostedAgentRunWinnerRequest,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/agent-runs/{id}/winner".format(
            id=quote(str(id), safe=""),
        ),
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> HostedAgentRun | Problem | None:
    if response.status_code == 200:
        response_200 = HostedAgentRun.from_dict(response.json())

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

    if response.status_code == 422:
        response_422 = Problem.from_dict(response.json())

        return response_422

    if response.status_code == 429:
        response_429 = Problem.from_dict(response.json())

        return response_429

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[HostedAgentRun | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    id: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: ChooseHostedAgentRunWinnerRequest,
) -> Response[HostedAgentRun | Problem]:
    """Choose another winner of a run that tried its task several times.

     The run takes over the candidate's outputs, and a follow-up run
    continues from its files while they are kept: 24 hours for a candidate
    that did not win. The run's state does not change and its end is not
    announced again. Any candidate that ended `succeeded` can be chosen,
    also one that failed the checks or the test. Choosing the first winner
    again takes the choice back. Requires hosted agent access and deploy
    write scope.

    Args:
        id (UUID):
        body (ChooseHostedAgentRunWinnerRequest): The candidate to make the winner of a run that
            fanned out.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[HostedAgentRun | Problem]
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
    id: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: ChooseHostedAgentRunWinnerRequest,
) -> HostedAgentRun | Problem | None:
    """Choose another winner of a run that tried its task several times.

     The run takes over the candidate's outputs, and a follow-up run
    continues from its files while they are kept: 24 hours for a candidate
    that did not win. The run's state does not change and its end is not
    announced again. Any candidate that ended `succeeded` can be chosen,
    also one that failed the checks or the test. Choosing the first winner
    again takes the choice back. Requires hosted agent access and deploy
    write scope.

    Args:
        id (UUID):
        body (ChooseHostedAgentRunWinnerRequest): The candidate to make the winner of a run that
            fanned out.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        HostedAgentRun | Problem
    """

    return sync_detailed(
        id=id,
        client=client,
        body=body,
    ).parsed


async def asyncio_detailed(
    id: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: ChooseHostedAgentRunWinnerRequest,
) -> Response[HostedAgentRun | Problem]:
    """Choose another winner of a run that tried its task several times.

     The run takes over the candidate's outputs, and a follow-up run
    continues from its files while they are kept: 24 hours for a candidate
    that did not win. The run's state does not change and its end is not
    announced again. Any candidate that ended `succeeded` can be chosen,
    also one that failed the checks or the test. Choosing the first winner
    again takes the choice back. Requires hosted agent access and deploy
    write scope.

    Args:
        id (UUID):
        body (ChooseHostedAgentRunWinnerRequest): The candidate to make the winner of a run that
            fanned out.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[HostedAgentRun | Problem]
    """

    kwargs = _get_kwargs(
        id=id,
        body=body,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    id: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: ChooseHostedAgentRunWinnerRequest,
) -> HostedAgentRun | Problem | None:
    """Choose another winner of a run that tried its task several times.

     The run takes over the candidate's outputs, and a follow-up run
    continues from its files while they are kept: 24 hours for a candidate
    that did not win. The run's state does not change and its end is not
    announced again. Any candidate that ended `succeeded` can be chosen,
    also one that failed the checks or the test. Choosing the first winner
    again takes the choice back. Requires hosted agent access and deploy
    write scope.

    Args:
        id (UUID):
        body (ChooseHostedAgentRunWinnerRequest): The candidate to make the winner of a run that
            fanned out.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        HostedAgentRun | Problem
    """

    return (
        await asyncio_detailed(
            id=id,
            client=client,
            body=body,
        )
    ).parsed
