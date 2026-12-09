import datetime
from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.problem import Problem
from ...models.scenario_efficiency_evidence import ScenarioEfficiencyEvidence
from ...types import UNSET, Response


def _get_kwargs(
    run_id: str,
    *,
    workload: str,
    deployment: UUID,
    from_: datetime.datetime,
    until: datetime.datetime,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    params["workload"] = workload

    json_deployment = str(deployment)
    params["deployment"] = json_deployment

    json_from_ = from_.isoformat()
    params["from"] = json_from_

    json_until = until.isoformat()
    params["until"] = json_until

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/dev/test-runs/{run_id}/efficiency".format(
            run_id=quote(str(run_id), safe=""),
        ),
        "params": params,
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Problem | ScenarioEfficiencyEvidence | None:
    if response.status_code == 200:
        response_200 = ScenarioEfficiencyEvidence.from_dict(response.json())

        return response_200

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
) -> Response[Problem | ScenarioEfficiencyEvidence]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    run_id: str,
    *,
    client: AuthenticatedClient | Client,
    workload: str,
    deployment: UUID,
    from_: datetime.datetime,
    until: datetime.datetime,
) -> Response[Problem | ScenarioEfficiencyEvidence]:
    """Read an isolated rehearsal's settled compute and request measurements.

     The run, workload and deployment must belong to the same active developer session. Returns pending
    until the requested window has complete metering and request telemetry.

    Args:
        run_id (str):
        workload (str):
        deployment (UUID):
        from_ (datetime.datetime):
        until (datetime.datetime):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | ScenarioEfficiencyEvidence]
    """

    kwargs = _get_kwargs(
        run_id=run_id,
        workload=workload,
        deployment=deployment,
        from_=from_,
        until=until,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    run_id: str,
    *,
    client: AuthenticatedClient | Client,
    workload: str,
    deployment: UUID,
    from_: datetime.datetime,
    until: datetime.datetime,
) -> Problem | ScenarioEfficiencyEvidence | None:
    """Read an isolated rehearsal's settled compute and request measurements.

     The run, workload and deployment must belong to the same active developer session. Returns pending
    until the requested window has complete metering and request telemetry.

    Args:
        run_id (str):
        workload (str):
        deployment (UUID):
        from_ (datetime.datetime):
        until (datetime.datetime):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | ScenarioEfficiencyEvidence
    """

    return sync_detailed(
        run_id=run_id,
        client=client,
        workload=workload,
        deployment=deployment,
        from_=from_,
        until=until,
    ).parsed


async def asyncio_detailed(
    run_id: str,
    *,
    client: AuthenticatedClient | Client,
    workload: str,
    deployment: UUID,
    from_: datetime.datetime,
    until: datetime.datetime,
) -> Response[Problem | ScenarioEfficiencyEvidence]:
    """Read an isolated rehearsal's settled compute and request measurements.

     The run, workload and deployment must belong to the same active developer session. Returns pending
    until the requested window has complete metering and request telemetry.

    Args:
        run_id (str):
        workload (str):
        deployment (UUID):
        from_ (datetime.datetime):
        until (datetime.datetime):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | ScenarioEfficiencyEvidence]
    """

    kwargs = _get_kwargs(
        run_id=run_id,
        workload=workload,
        deployment=deployment,
        from_=from_,
        until=until,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    run_id: str,
    *,
    client: AuthenticatedClient | Client,
    workload: str,
    deployment: UUID,
    from_: datetime.datetime,
    until: datetime.datetime,
) -> Problem | ScenarioEfficiencyEvidence | None:
    """Read an isolated rehearsal's settled compute and request measurements.

     The run, workload and deployment must belong to the same active developer session. Returns pending
    until the requested window has complete metering and request telemetry.

    Args:
        run_id (str):
        workload (str):
        deployment (UUID):
        from_ (datetime.datetime):
        until (datetime.datetime):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | ScenarioEfficiencyEvidence
    """

    return (
        await asyncio_detailed(
            run_id=run_id,
            client=client,
            workload=workload,
            deployment=deployment,
            from_=from_,
            until=until,
        )
    ).parsed
