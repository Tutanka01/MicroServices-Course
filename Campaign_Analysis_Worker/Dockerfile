# Official Python 3.11 slim image is used to reduce image size and improve build times
FROM python:3.11-slim

# Establish the working directory inside the container
WORKDIR /app

# Copy the requirements file first to leverage Docker layer caching
COPY requirements.txt .

# Install required libraries without saving temporary cache
RUN pip install --no-cache-dir -r requirements.txt

# Copy application source code into the container
COPY src/ ./src/

# Default environment variables (overridden by docker-compose)
ENV RABBITMQ_URL="amqp://analysis-worker:analysis-worker-pass@rabbitmq:5672/"
ENV FILE_SERVICE_URL="http://file-service:8080"
ENV LLM_SERVICE_URL="http://llm-api:8080"

# Run the analysis worker package
CMD ["python", "-m", "src.main"]