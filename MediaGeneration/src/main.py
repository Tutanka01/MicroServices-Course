import logging
from src.messaging.consumer import run_consumer
from src.config.settings import settings

def main():
    logging.basicConfig(
        level=logging.INFO,
        format="%(asctime)s %(levelname)s %(name)s - %(message)s",
    )
    logging.getLogger(__name__).info(
        "Starting %s (%s)", settings.app_name, settings.environment
    )
    run_consumer()

if __name__ == "__main__":
    main()
