from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.problem import Problem
from ...models.send_workflow_agent_message_body import SendWorkflowAgentMessageBody
from ...models.workflow_agent_turn import WorkflowAgentTurn
from ...types import Response


def _get_kwargs(
    slug: str,
    name: str,
    session: UUID,
    *,
    body: SendWorkflowAgentMessageBody,
    idempotency_key: str,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}
    headers["Idempotency-Key"] = idempotency_key

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/apps/{slug}/workflows/{name}/agent-sessions/{session}/messages".format(
            slug=quote(str(slug), safe=""),
            name=quote(str(name), safe=""),
            session=quote(str(session), safe=""),
        ),
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Problem | WorkflowAgentTurn | None:
    if response.status_code == 202:
        response_202 = WorkflowAgentTurn.from_dict(response.json())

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
) -> Response[Problem | WorkflowAgentTurn]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    slug: str,
    name: str,
    session: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: SendWorkflowAgentMessageBody,
    idempotency_key: str,
) -> Response[Problem | WorkflowAgentTurn]:
    """Admit one message as an independent workflow run.

     Each message runs as its own workflow; a retry with the same Idempotency-Key returns the recorded
    turn. Requires agent access, a production app without platform tenants and deploy write scope.

    Args:
        slug (str):
        name (str):
        session (UUID):
        idempotency_key (str):
        body (SendWorkflowAgentMessageBody):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | WorkflowAgentTurn]
    """

    kwargs = _get_kwargs(
        slug=slug,
        name=name,
        session=session,
        body=body,
        idempotency_key=idempotency_key,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    name: str,
    session: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: SendWorkflowAgentMessageBody,
    idempotency_key: str,
) -> Problem | WorkflowAgentTurn | None:
    """Admit one message as an independent workflow run.

     Each message runs as its own workflow; a retry with the same Idempotency-Key returns the recorded
    turn. Requires agent access, a production app without platform tenants and deploy write scope.

    Args:
        slug (str):
        name (str):
        session (UUID):
        idempotency_key (str):
        body (SendWorkflowAgentMessageBody):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | WorkflowAgentTurn
    """

    return sync_detailed(
        slug=slug,
        name=name,
        session=session,
        client=client,
        body=body,
        idempotency_key=idempotency_key,
    ).parsed


async def asyncio_detailed(
    slug: str,
    name: str,
    session: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: SendWorkflowAgentMessageBody,
    idempotency_key: str,
) -> Response[Problem | WorkflowAgentTurn]:
    """Admit one message as an independent workflow run.

     Each message runs as its own workflow; a retry with the same Idempotency-Key returns the recorded
    turn. Requires agent access, a production app without platform tenants and deploy write scope.

    Args:
        slug (str):
        name (str):
        session (UUID):
        idempotency_key (str):
        body (SendWorkflowAgentMessageBody):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | WorkflowAgentTurn]
    """

    kwargs = _get_kwargs(
        slug=slug,
        name=name,
        session=session,
        body=body,
        idempotency_key=idempotency_key,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    name: str,
    session: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: SendWorkflowAgentMessageBody,
    idempotency_key: str,
) -> Problem | WorkflowAgentTurn | None:
    """Admit one message as an independent workflow run.

     Each message runs as its own workflow; a retry with the same Idempotency-Key returns the recorded
    turn. Requires agent access, a production app without platform tenants and deploy write scope.

    Args:
        slug (str):
        name (str):
        session (UUID):
        idempotency_key (str):
        body (SendWorkflowAgentMessageBody):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | WorkflowAgentTurn
    """

    return (
        await asyncio_detailed(
            slug=slug,
            name=name,
            session=session,
            client=client,
            body=body,
            idempotency_key=idempotency_key,
        )
    ).parsed
