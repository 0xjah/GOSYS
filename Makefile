.PHONY: clean build run


build:
	go build -o gosys .

run: build
	./gosys

clean:
	go clean
	rm -f gosys
