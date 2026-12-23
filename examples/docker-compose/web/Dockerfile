FROM python:3.14-slim
WORKDIR /app
ENV PYTHONDONTWRITEBYTECODE=1
COPY requirements.txt .
RUN pip install --no-cache-dir --root-user-action=ignore -r requirements.txt
COPY . .
CMD ["gunicorn", "--bind=0.0.0.0:8080", "--reload", "--reload-engine=poll", "--access-logfile=-", "app:app"]
