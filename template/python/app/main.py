import os

from fastapi import FastAPI

from app.metrics import add_metrics


def create_app() -> FastAPI:
    version = os.environ.get("APP_VERSION", "dev")
    app = FastAPI(title="my-service", version=version)
    add_metrics(app, version)

    @app.get("/")
    def home():
        return {"service": "my-service", "version": version}

    # Launchpad sends traffic only while this answers.
    @app.get("/healthz")
    def healthz():
        return {"status": "ok"}

    return app


app = create_app()
