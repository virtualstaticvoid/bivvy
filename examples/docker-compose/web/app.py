import os

from flask import Flask
from redis import Redis

app = Flask(__name__)
redis = Redis(host=os.environ["REDIS_HOST"], decode_responses=True)


@app.get("/")
def index():
    return f"This page has been viewed {redis.incr('views')} times.\n"


@app.get("/healthz")
def healthz():
    redis.ping()
    return "ok\n"
