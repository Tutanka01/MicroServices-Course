"""OpenAPI documentation of the error responses. Only documentation: app.errors builds the real answers."""

from fastapi import FastAPI
from pydantic import BaseModel


class ErrorDetail(BaseModel):
    code: str
    message: str


class ErrorResponse(BaseModel):
    error: ErrorDetail
    correlationId: str


def errors(**codes: int) -> dict:
    """The error responses of a route, as CODE=status: errors(VALIDATION_ERROR=400, CONFLICT=409)."""
    return {status: {"model": ErrorResponse, "description": code} for code, status in codes.items()}


def without_422(app: FastAPI) -> None:
    """Drop FastAPI's automatic 422 from the contract: invalid requests get a 400 (app.errors)."""
    build = app.openapi

    def openapi() -> dict:
        if app.openapi_schema is None:
            schema = build()
            for operations in schema["paths"].values():
                for operation in operations.values():
                    operation["responses"].pop("422", None)
            for name in ("HTTPValidationError", "ValidationError"):
                schema["components"]["schemas"].pop(name, None)
        return app.openapi_schema

    app.openapi = openapi
