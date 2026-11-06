# Oficial Python 3.11 slim image is used to reduce the size of the final image and improve build times.
FROM python:3.11-slim

# Establish the working directory inside the container
WORKDIR /app

# Copy the requirements file to the working directory (Docker cache)
COPY requirements.txt .

# Install required libraries without saving temporary cache
RUN pip install --no-cache-dir -r requirements.txt

# Copy the rest of your service code into the container
COPY . .

# Command to run the worker (adjust 'main.py' to the actual name of your main file)
CMD ["python", "main.py"]