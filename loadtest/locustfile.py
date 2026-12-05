import json
import math
import random
import time

from locust import HttpUser, between, task


class IoTUser(HttpUser):
    wait_time = between(0.001, 0.01)

    def on_start(self):
        self.sequence = random.randint(0, 100000)

    @task
    def ingest(self):
        self.sequence += 1
        rps = 500 + 40 * math.sin(self.sequence / 25) + 12 * math.sin(self.sequence / 7) + random.gauss(0, 8)
        cpu = 45 + rps * 0.04 + random.gauss(0, 2)
        if random.random() < 0.01:
            rps += 180 + random.random() * 120
            cpu += 20 + random.random() * 10
        payload = {
            "timestamp": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()),
            "cpu": max(0.0, min(100.0, cpu)),
            "rps": max(0.0, rps),
            "device_id": "locust",
        }
        self.client.post("/metrics", json=payload, name="POST /metrics")
