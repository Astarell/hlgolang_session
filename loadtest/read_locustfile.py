import json
import time

from locust import HttpUser, between, task


class ReadUser(HttpUser):
    wait_time = between(0.05, 0.2)

    @task(3)
    def analyze(self):
        self.client.get("/analyze", name="GET /analyze")

    @task(1)
    def cache(self):
        self.client.get("/api/v1/cache/latest", name="GET /api/v1/cache/latest")
