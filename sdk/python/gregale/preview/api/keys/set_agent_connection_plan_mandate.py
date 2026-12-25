from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.agent_plan_mandate_request import AgentPlanMandateRequest
from ...models.agent_plan_mandate_response import AgentPlanMandateResponse
from ...models.problem import Problem
from ...types import Response


def _get_kwargs(
    id: str,
    *,
    body: AgentPlanMandateRequest,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "put",
        "url": "/v1/agent-connections/{id}/plan-mandate".format(
            id=quote(str(id), safe=""),
        ),
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> AgentPlanMandateResponse | Problem | None:
    if response.status_code == 200:
        response_200 = AgentPlanMandateResponse.from_dict(response.json())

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

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[AgentPlanMandateResponse | Problem]:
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
    body: AgentPlanMandateRequest,
) -> Response[AgentPlanMandateResponse | Problem]:
    """Let a connected agent upgrade the plan without asking.

     Lets the agent move the account to a higher plan, up to `max_plan`,
    without a person's approval, until the mandate expires. It covers
    upgrades only, and replaces a mandate the agent already has. The
    account gets an email each time the agent uses it. Lowering or
    cancelling the plan ends every mandate of the account. Needs an admin
    credential, a verified email and a recent sign-in check, as a plan
    change does. Answers 409 for an agent that acts in an organization or
    for one app.

    Args:
        id (str):
        body (AgentPlanMandateRequest): Lets an agent connection upgrade the plan without asking,
            up to max_plan.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[AgentPlanMandateResponse | Problem]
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
    body: AgentPlanMandateRequest,
) -> AgentPlanMandateResponse | Problem | None:
    """Let a connected agent upgrade the plan without asking.

     Lets the agent move the account to a higher plan, up to `max_plan`,
    without a person's approval, until the mandate expires. It covers
    upgrades only, and replaces a mandate the agent already has. The
    account gets an email each time the agent uses it. Lowering or
    cancelling the plan ends every mandate of the account. Needs an admin
    credential, a verified email and a recent sign-in check, as a plan
    change does. Answers 409 for an agent that acts in an organization or
    for one app.

    Args:
        id (str):
        body (AgentPlanMandateRequest): Lets an agent connection upgrade the plan without asking,
            up to max_plan.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        AgentPlanMandateResponse | Problem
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
    body: AgentPlanMandateRequest,
) -> Response[AgentPlanMandateResponse | Problem]:
    """Let a connected agent upgrade the plan without asking.

     Lets the agent move the account to a higher plan, up to `max_plan`,
    without a person's approval, until the mandate expires. It covers
    upgrades only, and replaces a mandate the agent already has. The
    account gets an email each time the agent uses it. Lowering or
    cancelling the plan ends every mandate of the account. Needs an admin
    credential, a verified email and a recent sign-in check, as a plan
    change does. Answers 409 for an agent that acts in an organization or
    for one app.

    Args:
        id (str):
        body (AgentPlanMandateRequest): Lets an agent connection upgrade the plan without asking,
            up to max_plan.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[AgentPlanMandateResponse | Problem]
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
    body: AgentPlanMandateRequest,
) -> AgentPlanMandateResponse | Problem | None:
    """Let a connected agent upgrade the plan without asking.

     Lets the agent move the account to a higher plan, up to `max_plan`,
    without a person's approval, until the mandate expires. It covers
    upgrades only, and replaces a mandate the agent already has. The
    account gets an email each time the agent uses it. Lowering or
    cancelling the plan ends every mandate of the account. Needs an admin
    credential, a verified email and a recent sign-in check, as a plan
    change does. Answers 409 for an agent that acts in an organization or
    for one app.

    Args:
        id (str):
        body (AgentPlanMandateRequest): Lets an agent connection upgrade the plan without asking,
            up to max_plan.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        AgentPlanMandateResponse | Problem
    """

    return (
        await asyncio_detailed(
            id=id,
            client=client,
            body=body,
        )
    ).parsed
