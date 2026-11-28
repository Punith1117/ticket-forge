# ADR-023: API Documentation and OpenAPI Specification Strategy

- **Status:** Accepted
- **Date:** 2026-11-28

## Context

TicketForge follows a modular monolith architecture with established HTTP handlers and DTOs across its application modules.

We need an API documentation solution that:

- Generates an OpenAPI 3.1 specification.
- Documents existing handlers and DTOs without architectural changes.
- Supports authentication, request/response schemas, status codes, and examples.
- Provides an interactive API reference.
- Avoids unnecessary code generation, DTO duplication, and mapping layers.

The primary consideration is that documentation tooling should adapt to the existing architecture rather than dictate it.

## Decision

We will use:

| Responsibility | Technology |
| --- | --- |
| Documentation generator | Swag v2.0.0-rc6 |
| Specification | OpenAPI 3.1 |
| Documentation UI | Scalar |
| Documentation source | Go annotations and existing DTOs |

We will follow a **code-first approach**.

- Swag annotations will document existing HTTP handlers and DTOs.
- Existing DTOs remain authoritative for API request and response representations.
- Generated OpenAPI specifications remain independent artifacts.
- Scalar will consume the generated specification and provide interactive API documentation.
- Generation will be reproducible through the Makefile.

We will not introduce generated request/response models or modify handler signatures solely for documentation purposes.

## Alternatives Considered

### oapi-codegen (Contract-first)

Generates Go models, server interfaces, and boilerplate from an OpenAPI specification.

**Advantages:**

- OpenAPI as the primary API contract.
- Generated types and compile-time interface enforcement.
- Excellent for contract-first development and SDK generation.

**Disadvantages:**

- Existing handlers would need adaptation to generated interfaces.
- Existing DTOs would need reconciliation with generated models.
- Introduces additional mapping layers between generated types and application DTOs.
- Requires architectural changes to handler registration and response handling.

**Decision:** Rejected.

While technically capable, adopting it now would introduce unnecessary architectural overhead into an already established application.

### Swag v1 (Swagger 2.0)

Mature, annotation-based Go documentation generator.

**Decision:** Rejected because it targets Swagger 2.0 rather than the required OpenAPI 3.1 format.

### Manual OpenAPI specification

Maintaining YAML/JSON independently of the Go application.

**Advantages:** Complete specification control and generator independence.

**Disadvantages:** Duplicates DTO schemas and creates additional maintenance overhead and potential documentation drift.

**Decision:** Rejected in favor of documenting existing Go types.

## Documentation UI Alternatives

### Scalar — Selected

Modern API reference interface with interactive requests, authentication support, and clear schema presentation.

### Swagger UI — Rejected

Mature and widely adopted, but Scalar is preferred for its overall documentation experience. This is a presentation preference, not a technical limitation.

### Redoc — Rejected

Excellent for static API reference documentation, but Scalar better matches our interactive API exploration requirements.

*These are UI alternatives, independent of the OpenAPI generation strategy.*

## Consequences

**Positive:**

- Existing architecture and handler signatures remain unchanged.
- No duplicate DTOs or generated server interfaces.
- OpenAPI 3.1 specification available for future SDK generation and API tooling.
- Documentation maintained alongside implementation.

**Negative:**

- Developers must maintain Swag annotations.
- Documentation can drift if annotations are not updated.
- Swag-specific syntax introduces tooling dependency.
- RC6 carries potential upgrade and compatibility risks.

## Architectural Constraints

1. Existing handlers and DTOs must not be replaced solely for documentation.
2. Service and repository layers must not depend on Swag.
3. Internal database and sqlc models must not automatically become public API schemas.
4. Documentation generation must not become a runtime dependency.
5. Documented authentication, status codes, and schemas must reflect actual application behavior.

## Validation and Future Considerations

- Generation must be reproducible through the Makefile.
- Validate generated specifications against OpenAPI 3.1.
- Verify endpoint coverage, schemas, and authentication requirements.
- Review generated specification changes alongside API changes.

Future possibilities include automated contract validation, TypeScript SDK generation, and versioned API specifications.

Contract-first tooling such as `oapi-codegen` can be reconsidered if future requirements justify independently maintained API contracts.

## Final Decision

TicketForge will use **Swag v2.0.0-rc6 with OpenAPI 3.1 and Scalar**.

This approach preserves the existing application architecture while providing a standards-based, interactive API documentation experience.

**Document the application we have, rather than restructuring the application around a documentation generator.**
