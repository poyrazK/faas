from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.agent_plan_mandate_response import AgentPlanMandateResponse
from ...models.problem import Problem
from ...types import Response


def _get_kwargs(
    id: str,
) -> dict[str, Any]:

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/agent-connections/{id}/plan-mandate".format(
            id=quote(str(id), safe=""),
        ),
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> AgentPlanMandateResponse | Problem | None:
    if response.status_code == 200:
        response_200 = AgentPlanMandateResponse.from_dict(response.json())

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
) -> Response[AgentPlanMandateResponse | Problem]:
    """Read which plan a connected agent may upgrade to without asking.

     The plan mandate of one of the account's agents: the highest plan it
    may move the account to without a person's approval, that plan's
    monthly price, and when the mandate ends. `active` is false when the
    agent has no mandate, or it expired. An agent key may read only its
    own. Answers 404 on accounts without agent plan purchases.

    Args:
        id (str):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[AgentPlanMandateResponse | Problem]
    """

    kwargs = _get_kwargs(
        id=id,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    id: str,
    *,
    client: AuthenticatedClient | Client,
) -> AgentPlanMandateResponse | Problem | None:
    """Read which plan a connected agent may upgrade to without asking.

     The plan mandate of one of the account's agents: the highest plan it
    may move the account to without a person's approval, that plan's
    monthly price, and when the mandate ends. `active` is false when the
    agent has no mandate, or it expired. An agent key may read only its
    own. Answers 404 on accounts without agent plan purchases.

    Args:
        id (str):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        AgentPlanMandateResponse | Problem
    """

    return sync_detailed(
        id=id,
        client=client,
    ).parsed


async def asyncio_detailed(
    id: str,
    *,
    client: AuthenticatedClient | Client,
) -> Response[AgentPlanMandateResponse | Problem]:
    """Read which plan a connected agent may upgrade to without asking.

     The plan mandate of one of the account's agents: the highest plan it
    may move the account to without a person's approval, that plan's
    monthly price, and when the mandate ends. `active` is false when the
    agent has no mandate, or it expired. An agent key may read only its
    own. Answers 404 on accounts without agent plan purchases.

    Args:
        id (str):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[AgentPlanMandateResponse | Problem]
    """

    kwargs = _get_kwargs(
        id=id,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    id: str,
    *,
    client: AuthenticatedClient | Client,
) -> AgentPlanMandateResponse | Problem | None:
    """Read which plan a connected agent may upgrade to without asking.

     The plan mandate of one of the account's agents: the highest plan it
    may move the account to without a person's approval, that plan's
    monthly price, and when the mandate ends. `active` is false when the
    agent has no mandate, or it expired. An agent key may read only its
    own. Answers 404 on accounts without agent plan purchases.

    Args:
        id (str):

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
        )
    ).parsed
