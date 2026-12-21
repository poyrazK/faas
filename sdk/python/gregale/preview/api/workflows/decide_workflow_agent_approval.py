from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.decide_workflow_agent_approval_body import DecideWorkflowAgentApprovalBody
from ...models.decide_workflow_agent_approval_response_200 import DecideWorkflowAgentApprovalResponse200
from ...models.problem import Problem
from ...types import Response


def _get_kwargs(
    slug: str,
    name: str,
    session: UUID,
    run: UUID,
    approval: str,
    *,
    body: DecideWorkflowAgentApprovalBody,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/apps/{slug}/workflows/{name}/agent-sessions/{session}/runs/{run}/approvals/{approval}".format(
            slug=quote(str(slug), safe=""),
            name=quote(str(name), safe=""),
            session=quote(str(session), safe=""),
            run=quote(str(run), safe=""),
            approval=quote(str(approval), safe=""),
        ),
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> DecideWorkflowAgentApprovalResponse200 | Problem | None:
    if response.status_code == 200:
        response_200 = DecideWorkflowAgentApprovalResponse200.from_dict(response.json())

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
) -> Response[DecideWorkflowAgentApprovalResponse200 | Problem]:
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
    run: UUID,
    approval: str,
    *,
    client: AuthenticatedClient | Client,
    body: DecideWorkflowAgentApprovalBody,
) -> Response[DecideWorkflowAgentApprovalResponse200 | Problem]:
    """Approve or reject a pending tool call.

     A decision is final; a second decision returns 409. Requires agent access and deploy write scope for
    the production app.

    Args:
        slug (str):
        name (str):
        session (UUID):
        run (UUID):
        approval (str):
        body (DecideWorkflowAgentApprovalBody):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[DecideWorkflowAgentApprovalResponse200 | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        name=name,
        session=session,
        run=run,
        approval=approval,
        body=body,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    name: str,
    session: UUID,
    run: UUID,
    approval: str,
    *,
    client: AuthenticatedClient | Client,
    body: DecideWorkflowAgentApprovalBody,
) -> DecideWorkflowAgentApprovalResponse200 | Problem | None:
    """Approve or reject a pending tool call.

     A decision is final; a second decision returns 409. Requires agent access and deploy write scope for
    the production app.

    Args:
        slug (str):
        name (str):
        session (UUID):
        run (UUID):
        approval (str):
        body (DecideWorkflowAgentApprovalBody):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        DecideWorkflowAgentApprovalResponse200 | Problem
    """

    return sync_detailed(
        slug=slug,
        name=name,
        session=session,
        run=run,
        approval=approval,
        client=client,
        body=body,
    ).parsed


async def asyncio_detailed(
    slug: str,
    name: str,
    session: UUID,
    run: UUID,
    approval: str,
    *,
    client: AuthenticatedClient | Client,
    body: DecideWorkflowAgentApprovalBody,
) -> Response[DecideWorkflowAgentApprovalResponse200 | Problem]:
    """Approve or reject a pending tool call.

     A decision is final; a second decision returns 409. Requires agent access and deploy write scope for
    the production app.

    Args:
        slug (str):
        name (str):
        session (UUID):
        run (UUID):
        approval (str):
        body (DecideWorkflowAgentApprovalBody):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[DecideWorkflowAgentApprovalResponse200 | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        name=name,
        session=session,
        run=run,
        approval=approval,
        body=body,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    name: str,
    session: UUID,
    run: UUID,
    approval: str,
    *,
    client: AuthenticatedClient | Client,
    body: DecideWorkflowAgentApprovalBody,
) -> DecideWorkflowAgentApprovalResponse200 | Problem | None:
    """Approve or reject a pending tool call.

     A decision is final; a second decision returns 409. Requires agent access and deploy write scope for
    the production app.

    Args:
        slug (str):
        name (str):
        session (UUID):
        run (UUID):
        approval (str):
        body (DecideWorkflowAgentApprovalBody):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        DecideWorkflowAgentApprovalResponse200 | Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            name=name,
            session=session,
            run=run,
            approval=approval,
            client=client,
            body=body,
        )
    ).parsed
